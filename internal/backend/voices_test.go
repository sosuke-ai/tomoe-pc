package backend

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/diarize"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/internal/voices"
)

// voicesApp is an app over an empty data directory with one saved meeting
// in which a voice profile named a speaker.
func voicesApp(t *testing.T, meeting func(*config.MeetingConfig)) *App {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg := config.DefaultConfig()
	meeting(&cfg.Meeting)
	a := NewApp()
	a.cfg = cfg
	a.store = session.NewStore(config.SessionDir())
	sess := &session.Session{ID: "s1", Title: "Standup", CreatedAt: time.Now(),
		Segments:   []session.Segment{{Speaker: "Person 2 (Ana Lee)", Source: "monitor", StartTime: 0, EndTime: 40}},
		VoiceNames: []session.VoiceName{{Label: "Person 2 (Ana Lee)", Name: "Ana Lee", Profile: "p1", Model: "eres2net-en", Similarity: 0.8}},
	}
	if err := a.store.Save(sess); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestVoicesPageOffByDefault(t *testing.T) {
	a := voicesApp(t, func(*config.MeetingConfig) {})
	view, err := a.Voices()
	if err != nil {
		t.Fatal(err)
	}
	if view.Enabled || view.Engine != "" || len(view.NamedByVoice) != 0 || len(view.Unknown) != 0 || len(view.Profiles) != 0 {
		t.Errorf("with no engine the page should be off and empty: %+v", view)
	}
	if _, err := a.LearnVoicesFromSavedSessions(); !errors.Is(err, diarize.ErrVoiceRecognitionOff) {
		t.Errorf("learning with recognition off: %v", err)
	}
	for _, act := range []func() error{
		func() error { return a.RenameVoice("eres2net-en", "p1", "Ana") },
		func() error { return a.ForgetVoice("eres2net-en", "p1") },
		func() error { return a.ConfirmVoice("eres2net-en", "p1") },
		func() error { return a.NotThem("s1", "Person 2 (Ana Lee)") },
	} {
		if err := act(); !errors.Is(err, diarize.ErrVoiceRecognitionOff) {
			t.Errorf("a Voices page action with recognition off: %v", err)
		}
	}
	a.unforgetVoice("Ana Lee")
	if _, err := os.Stat(filepath.Join(config.DataDir(), "voices")); !os.IsNotExist(err) {
		t.Errorf("voice prints were written with recognition off (%v)", err)
	}
}

func TestVoicesPageWithTheLocalEngine(t *testing.T) {
	for name, pick := range map[string]func(*config.MeetingConfig){
		"voice_recognition": func(m *config.MeetingConfig) { m.VoiceRecognition = "local" },
		"voice_profiles":    func(m *config.MeetingConfig) { m.VoiceProfiles = true },
	} {
		a := voicesApp(t, pick)
		view, err := a.Voices()
		if err != nil {
			t.Fatal(err)
		}
		if !view.Enabled || view.Engine != voices.EngineName || len(view.NamedByVoice) != 1 || view.NamedByVoice[0].Name != "Ana Lee" {
			t.Errorf("%s: %+v", name, view)
		}
		if _, err := a.voiceStore("eres2net-en"); err != nil {
			t.Errorf("%s: the local engine's own tools: %v", name, err)
		}
	}
}
