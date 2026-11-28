package diarize

import (
	"encoding/gob"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/internal/voices"
)

// savedMeeting writes a saved meeting to dir: 60 six-second windows
// taking turns between two people, each one's fingerprints along their own
// axis, the user having named both.
func savedMeeting(t *testing.T, dir string) *session.Session {
	t.Helper()
	frames := make([][]int8, 60)
	for f := range frames {
		frames[f] = []int8{1}
	}
	p := &Prepared{Meta: Meta{SampleRate: 10, WindowSize: 60, WindowShift: 60, ReceptiveFieldSize: 1, ReceptiveFieldShift: 1}, NumSamples: 3600}
	sess := &session.Session{ID: "m1", CreatedAt: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)}
	for c := 0; c < 60; c++ {
		p.Labels = append(p.Labels, frames)
		p.Pairs = append(p.Pairs, ChunkSpeaker{Chunk: c})
		e := make([]float32, 4)
		e[c%2] = 1
		p.Embeddings = append(p.Embeddings, e)
		name := []string{"Ana Lee", "Ben Ode"}[c%2]
		sess.Segments = append(sess.Segments, session.Segment{Speaker: name, Source: "monitor", StartTime: float64(6 * c), EndTime: float64(6*c) + 5.9})
	}
	f, err := os.Create(filepath.Join(dir, "diarization.gob"))
	if err != nil {
		t.Fatal(err)
	}
	if err := gob.NewEncoder(f).Encode(p); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, _ := json.Marshal(StreamInfo{Model: "eres2net-en"})
	if err := os.WriteFile(filepath.Join(dir, "diarization.json"), info, 0o644); err != nil {
		t.Fatal(err)
	}
	return sess
}

func TestVoiceRecognitionOffByDefault(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	m := config.DefaultConfig().Meeting
	if e, err := VoiceEngine(m); e != nil || err != nil {
		t.Fatalf("default settings pick an engine: %v, %v", e, err)
	}
	dir := t.TempDir()
	sess := savedMeeting(t, dir)
	if _, err := LearnSaved(m, dir, sess, nil); !errors.Is(err, ErrVoiceRecognitionOff) {
		t.Errorf("learning with recognition off: %v, want ErrVoiceRecognitionOff", err)
	}
	if _, err := os.Stat(filepath.Join(config.DataDir(), "voices")); !os.IsNotExist(err) {
		t.Errorf("voice prints were written with recognition off (%v)", err)
	}
	if call := callVoices(recognizer{}, map[int]voices.Voice{0: voiceAlong(0, 20)}, nil, nil); len(call.named)+len(call.doubts) != 0 {
		t.Errorf("no engine named someone: %+v", call)
	}
}

func TestVoiceProfilesSettingIsTheLocalEngine(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	old := config.DefaultConfig().Meeting
	old.VoiceProfiles = true // a config from before voice_recognition
	e, err := VoiceEngine(old)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.(*voices.Engine); !ok {
		t.Fatalf("voice_profiles = true gives a %T, want the local engine", e)
	}
	picked := config.DefaultConfig().Meeting
	picked.VoiceRecognition = "local"
	if e2, _ := VoiceEngine(picked); e2 != e {
		t.Error("one engine per name per process: the app's edits and a meeting's learning should go through the same one")
	}

	dir := t.TempDir()
	sess := savedMeeting(t, dir)
	names, err := LearnSaved(old, dir, sess, nil)
	if err != nil || len(names) != 2 {
		t.Fatalf("learnt %v, %v", names, err)
	}
	path := voices.Path(config.DataDir(), "eres2net-en")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("profiles not at %s: %v", path, err)
	}
	store, _ := e.(*voices.Engine).Store("eres2net-en")
	if ps := store.Profiles(); len(ps) != 2 || ps[0].Meetings[0].Source != voices.FromNamed {
		t.Errorf("profiles %+v", ps)
	}

	picked.VoiceRecognition = "no-such-engine"
	if _, err := VoiceEngine(picked); err == nil {
		t.Error("an engine nobody registered should be an error")
	}
}
