package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/diarize"
	"github.com/sosuke-ai/tomoe-pc/internal/models"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// retranscribeWithDiarizer identifies a saved meeting's speakers with
// Tomoe's own diarizer (diarize.DiarizeSaved), as a meeting diarized while
// it's recorded, and saves the session. done is false, with no error, when
// the session has no system audio to diarize: the caller falls back to the
// previous pass.
func retranscribeWithDiarizer(cfg *config.Config, status *models.Status, store *session.Store, sess *session.Session) (done bool, err error) {
	_, monitor, err := loadReplayTracks(sess)
	if err != nil {
		return false, err
	}
	if len(monitor) == 0 {
		return false, nil
	}
	dir := filepath.Join(config.SessionDir(), sess.ID)
	// A meeting diarized before knows where its system audio starts; for
	// one recorded before that, it's found from the audio.
	offset := diarize.MonitorOffset(sess.Segments, monitor)
	if _, info, err := diarize.LoadSaved(dir); err == nil {
		offset = info.Offset
	}
	before := speakerCount(sess)
	began := time.Now()
	orig, err := os.ReadFile(filepath.Join(dir, "session.json"))
	if err != nil {
		return false, err
	}
	if err := diarize.DiarizeSaved(cfg.Meeting, status, sess.Language, dir, sess, monitor, offset, savedHints(dir, sess, cfg.Meeting.SnapReadsToInvitees)); err != nil {
		return false, fmt.Errorf("diarization failed: %w", err)
	}
	backup := filepath.Join(dir, "session.json.bak-retranscribe-"+time.Now().Format("20060102-150405"))
	if err := os.WriteFile(backup, orig, 0o644); err != nil {
		return false, fmt.Errorf("backing up session.json: %w", err)
	}
	if err := store.Save(sess); err != nil {
		return false, fmt.Errorf("saving session: %w", err)
	}
	fmt.Printf("Done in %.0fs: %d speakers on the system audio (was %d); system audio starts %+.2fs into the lines' clock. The previous session.json is %s.\n",
		time.Since(began).Seconds(), speakerCount(sess), before, offset, filepath.Base(backup))
	return true, nil
}

// speakerCount is how many distinct labels a session's system-audio lines carry.
func speakerCount(sess *session.Session) int {
	seen := map[string]bool{}
	for _, s := range sess.Segments {
		if s.Source == "monitor" {
			seen[s.Speaker] = true
		}
	}
	return len(seen)
}
