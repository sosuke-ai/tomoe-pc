package backend

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	ipublish "github.com/sosuke-ai/tomoe-pc/internal/publish"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// The Export dialog's Send buttons: whether a session was sent, whether it
// changed since, and that replacing it takes asking.
func TestPublishSessionFromTheApp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))

	plugin := filepath.Join(home, "plugin")
	script := "#!/bin/sh\ncat >/dev/null\necho '{\"version\":1,\"receipt\":{\"id\":\"r-1\",\"message\":\"uploaded\"}}'\n"
	if err := os.WriteFile(plugin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Publish = []config.PublishConfig{{Name: "mark", Command: []string{plugin}}}
	if err := config.Save(cfg, config.Path()); err != nil {
		t.Fatal(err)
	}
	store := session.NewStore(config.SessionDir())
	sess := &session.Session{ID: "0b9f6c1e-0000-4000-8000-0000000000a1", Title: "Retro", CreatedAt: time.Now(),
		Segments: []session.Segment{{ID: "1", Speaker: "You", Source: "mic", Text: "Hello.", StartTime: 1, EndTime: 2}}}
	if err := store.Save(sess); err != nil {
		t.Fatal(err)
	}
	a := &App{}

	views, err := a.ListPublishers(sess.ID)
	if err != nil || len(views) != 1 || views[0].SentAt != "" || views[0].Changed {
		t.Fatalf("before sending: %+v, %v", views, err)
	}
	if text, err := a.PublishSession(sess.ID, "mark", false); err != nil || !strings.HasPrefix(text, `sent "Retro"`) {
		t.Fatalf("first send: %q, %v", text, err)
	}

	// Sent and unchanged: no warning; sending again says it's up to date.
	views, _ = a.ListPublishers(sess.ID)
	if views[0].SentAt == "" || views[0].Changed || views[0].ResendWarning != "" {
		t.Errorf("sent, unchanged: %+v", views[0])
	}
	if text, err := a.PublishSession(sess.ID, "mark", false); err != nil || !strings.HasPrefix(text, "up to date: ") {
		t.Errorf("resend, unchanged: %q, %v", text, err)
	}

	// Changed since: the dialog gets the warning, and only replace sends.
	sess.Title, sess.TitleSet = "Retro, renamed", true
	if err := store.Save(sess); err != nil {
		t.Fatal(err)
	}
	views, _ = a.ListPublishers(sess.ID)
	if !views[0].Changed || !strings.Contains(views[0].ResendWarning, ipublish.ReplaceWarning) {
		t.Errorf("sent, changed: %+v", views[0])
	}
	if _, err := a.PublishSession(sess.ID, "mark", false); !errors.Is(err, ipublish.ErrAlreadySent) {
		t.Errorf("resend, changed, without replace: %v", err)
	}
	if text, err := a.PublishSession(sess.ID, "mark", true); err != nil || !strings.HasPrefix(text, `sent "Retro, renamed"`) {
		t.Errorf("resend, changed, replace: %q, %v", text, err)
	}
	if views, _ = a.ListPublishers(sess.ID); views[0].Changed {
		t.Errorf("after replacing: %+v", views[0])
	}
}
