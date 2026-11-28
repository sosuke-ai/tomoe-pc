package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	ipublish "github.com/sosuke-ai/tomoe-pc/internal/publish"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/publish"
)

// publishHome points Tomoe at a temporary config, data and state folder
// holding two synthetic sessions, and returns the sessions' ids.
func publishHome(t *testing.T) (older, newer string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	store := session.NewStore(config.SessionDir())
	for i, s := range []struct{ id, title, day string }{
		{"aaaa0000-0000-4000-8000-000000000001", "Retro", "2026-11-02"},
		{"bbbb0000-0000-4000-8000-000000000002", "Planning", "2026-11-20"},
	} {
		at, _ := time.Parse("2006-01-02", s.day)
		sess := &session.Session{ID: s.id, Title: s.title, CreatedAt: at, Segments: []session.Segment{
			{ID: "1", Speaker: "You", Source: "mic", Text: "Line " + string(rune('A'+i)), StartTime: 1, EndTime: 2},
		}}
		if err := store.Save(sess); err != nil {
			t.Fatal(err)
		}
	}
	return "aaaa0000-0000-4000-8000-000000000001", "bbbb0000-0000-4000-8000-000000000002"
}

// fakePlugin writes a plug-in script that records each request it gets
// into log (one JSON line each) and answers with a receipt.
func fakePlugin(t *testing.T, log string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plugin")
	script := `#!/bin/sh
req=$(cat)
printf '%s\n' "$req" >> "` + log + `"
echo '{"version":1,"receipt":{"id":"remote-1","message":"uploaded"}}'
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func setPublishers(t *testing.T, entries ...config.PublishConfig) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Publish = entries
	if err := config.Save(cfg, config.Path()); err != nil {
		t.Fatal(err)
	}
}

func requestsIn(t *testing.T, log string) []publish.Request {
	t.Helper()
	data, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []publish.Request
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var req publish.Request
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			t.Fatalf("bad request line %q: %v", line, err)
		}
		out = append(out, req)
	}
	return out
}

func TestSessionPublish(t *testing.T) {
	older, newer := publishHome(t)
	ctx := context.Background()
	var out, logw bytes.Buffer

	if err := publishSessions(ctx, &out, &logw, []string{older}, "", nil, false, false); err == nil || !strings.Contains(err.Error(), "no publishers are set up") {
		t.Fatalf("with nothing set up: %v", err)
	}

	calls := filepath.Join(t.TempDir(), "calls")
	setPublishers(t, config.PublishConfig{Name: "mark", Command: []string{fakePlugin(t, calls)}, Settings: map[string]any{"you_name": "Robin Vale"}})

	if err := publishSessions(ctx, &out, &logw, nil, "", nil, false, false); err == nil {
		t.Error("no sessions named should be an error")
	}

	// One publisher set up: --to isn't needed; a prefix names the session.
	out.Reset()
	if err := publishSessions(ctx, &out, &logw, []string{older[:6]}, "", nil, false, false); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != `mark: sent "Retro" (id remote-1): uploaded`+"\n" {
		t.Errorf("output = %q", got)
	}
	reqs := requestsIn(t, calls)
	if len(reqs) != 1 || reqs[0].Transcript.SessionID != older || reqs[0].Previous != nil || reqs[0].Settings["you_name"] != "Robin Vale" {
		t.Fatalf("requests = %+v", reqs)
	}
	if kept, _ := ipublish.NewReceipts(ipublish.DefaultReceiptDir()).Load(older, "mark"); kept == nil || kept.ID != "remote-1" {
		t.Errorf("receipt = %+v", kept)
	}

	// Sent already and unchanged: up to date, nothing sent.
	out.Reset()
	if err := publishSessions(ctx, &out, &logw, []string{older}, "", nil, false, false); err != nil {
		t.Errorf("an unchanged session sent before: %v", err)
	}
	if !strings.HasPrefix(out.String(), `mark: up to date: "Retro" was sent on `) {
		t.Errorf("output = %q", out.String())
	}

	// Changed since: named again without --replace, it isn't sent, and
	// says what replacing would do.
	store := session.NewStore(config.SessionDir())
	sess, _ := store.Load(older)
	sess.Segments[0].Speaker = "Robin"
	if err := store.Save(sess); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err := publishSessions(ctx, &out, &logw, []string{older}, "", nil, false, false)
	if err == nil || err.Error() != "1 already sent; nothing was replaced" {
		t.Errorf("a named session changed since it was sent, no --replace: %v", err)
	}
	if !strings.Contains(out.String(), "mark: not sent: already sent on ") || !strings.Contains(out.String(), "Add --replace to send again; "+ipublish.ReplaceWarning) {
		t.Errorf("output = %q", out.String())
	}
	if reqs := requestsIn(t, calls); len(reqs) != 1 {
		t.Errorf("%d requests; the session sent before went again", len(reqs))
	}

	// --since sends what it finds that wasn't sent, skipping the rest
	// without an error.
	out.Reset()
	if err := publishSessions(ctx, &out, &logw, nil, "2026-11-01", []string{"mark"}, false, false); err != nil {
		t.Fatalf("--since with one session sent before: %v", err)
	}
	reqs = requestsIn(t, calls)
	if len(reqs) != 2 || reqs[1].Transcript.SessionID != newer {
		t.Errorf("after --since: %d requests: %+v", len(reqs), reqs)
	}

	// --replace sends it again, with the earlier receipt.
	out.Reset()
	if err := publishSessions(ctx, &out, &logw, []string{older}, "", nil, false, true); err != nil {
		t.Fatal(err)
	}
	reqs = requestsIn(t, calls)
	if len(reqs) != 3 || reqs[2].Transcript.SessionID != older || reqs[2].Previous == nil || reqs[2].Previous.ID != "remote-1" ||
		reqs[2].Transcript.Segments[0].Speaker != "Robin" {
		t.Errorf("after --replace: %d requests: %+v", len(reqs), reqs)
	}

	if err := publishSessions(ctx, &out, &logw, []string{older}, "last tuesday", nil, false, false); err == nil {
		t.Error("a bad --since should be an error")
	}
	if err := publishSessions(ctx, &out, &logw, []string{older}, "", []string{"wiki"}, false, false); err == nil || !strings.Contains(err.Error(), `"wiki"`) {
		t.Errorf("an unknown --to: %v", err)
	}
}

func TestSessionPublishDryRunSendsNothing(t *testing.T) {
	older, _ := publishHome(t)
	calls := filepath.Join(t.TempDir(), "calls")
	setPublishers(t, config.PublishConfig{Name: "mark", Command: []string{fakePlugin(t, calls)}})
	var out, logw bytes.Buffer
	if err := publishSessions(context.Background(), &out, &logw, []string{older}, "", nil, true, false); err != nil {
		t.Fatal(err)
	}
	if reqs := requestsIn(t, calls); len(reqs) != 0 {
		t.Errorf("--dry-run ran the plug-in %d times", len(reqs))
	}
	var req publish.Request
	if err := json.Unmarshal(out.Bytes(), &req); err != nil {
		t.Fatalf("--dry-run printed %q: %v", out.String(), err)
	}
	if req.Version != 1 || req.Action != "publish" || req.Publisher != "mark" || req.Transcript == nil || req.Transcript.Segments[0].Text != "Line A" {
		t.Errorf("dry-run request = %+v", req)
	}
}

func TestSessionPublishSeveralPublishers(t *testing.T) {
	older, _ := publishHome(t)
	calls := filepath.Join(t.TempDir(), "calls")
	plugin := fakePlugin(t, calls)
	setPublishers(t, config.PublishConfig{Name: "mark", Command: []string{plugin}}, config.PublishConfig{Name: "wiki", Command: []string{plugin}})
	var out, logw bytes.Buffer
	if err := publishSessions(context.Background(), &out, &logw, []string{older}, "", nil, false, false); err == nil || !strings.Contains(err.Error(), "pick with --to") {
		t.Errorf("several publishers and no --to: %v", err)
	}
	if err := publishSessions(context.Background(), &out, &logw, []string{older}, "", []string{"wiki"}, false, false); err != nil {
		t.Fatal(err)
	}
	if reqs := requestsIn(t, calls); len(reqs) != 1 || reqs[0].Publisher != "wiki" {
		t.Errorf("requests = %+v", reqs)
	}
}

func TestSessionPublishReportsFailure(t *testing.T) {
	older, _ := publishHome(t)
	bad := filepath.Join(t.TempDir(), "bad")
	if err := os.WriteFile(bad, []byte("#!/bin/sh\ncat >/dev/null\necho 'not signed in' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	setPublishers(t, config.PublishConfig{Name: "mark", Command: []string{bad}})
	var out, logw bytes.Buffer
	err := publishSessions(context.Background(), &out, &logw, []string{older}, "", nil, false, false)
	if err == nil || err.Error() != "1 of 1 failed" {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(out.String(), "mark: not sent: exited with status 2: not signed in\n") {
		t.Errorf("output = %q", out.String())
	}
	if !strings.Contains(logw.String(), "publish mark: not signed in") {
		t.Errorf("the plug-in's standard error should reach the log: %q", logw.String())
	}
}

func TestSessionUnpublish(t *testing.T) {
	older, newer := publishHome(t)
	calls := filepath.Join(t.TempDir(), "calls")
	setPublishers(t, config.PublishConfig{Name: "mark", Command: []string{fakePlugin(t, calls)}})
	var out, logw bytes.Buffer
	ctx := context.Background()
	if err := publishSessions(ctx, &out, &logw, []string{older}, "", nil, false, false); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := unpublishSessions(ctx, &out, &logw, []string{older, newer}, "", nil); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "mark: deleted \"Retro\" (id remote-1)\n"+newer+": not sent anywhere\n" {
		t.Errorf("output = %q", got)
	}
	reqs := requestsIn(t, calls)
	if len(reqs) != 2 || reqs[1].Action != "unpublish" || reqs[1].Previous == nil || reqs[1].Previous.ID != "remote-1" {
		t.Errorf("requests = %+v", reqs)
	}
	if kept, _ := ipublish.NewReceipts(ipublish.DefaultReceiptDir()).Load(older, "mark"); kept != nil {
		t.Errorf("receipt kept after unpublish: %+v", kept)
	}
}

// TestDryRunShowsSettingsAsWritten: --dry-run prints a publisher's
// settings as written, never what a $(command) in them fetched; the
// plug-in itself gets the fetched value.
func TestDryRunShowsSettingsAsWritten(t *testing.T) {
	older, _ := publishHome(t)
	calls := filepath.Join(t.TempDir(), "calls")
	setPublishers(t, config.PublishConfig{Name: "mark", Command: []string{fakePlugin(t, calls)},
		Settings: map[string]any{"pat": "$(echo czNjcmV0 | base64 -d)"}})
	var out, logw bytes.Buffer
	if err := publishSessions(context.Background(), &out, &logw, []string{older}, "", nil, true, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "s3cret") || !strings.Contains(out.String(), "$(echo czNjcmV0 | base64 -d)") {
		t.Errorf("--dry-run printed:\n%s", out.String())
	}
	out.Reset()
	if err := publishSessions(context.Background(), &out, &logw, []string{older}, "", nil, false, false); err != nil {
		t.Fatal(err)
	}
	if reqs := requestsIn(t, calls); len(reqs) != 1 || reqs[0].Settings["pat"] != "s3cret" {
		t.Errorf("the plug-in got %+v", reqs)
	}
}

// TestNoFetchedSecretInOutput: `tomoe config` and the app's GetConfig
// view show $(echo s3cret) in an ICS URL and in plug-in settings as
// written, never the URL or setting it expands to; --dry-run notes that
// the real request carries the expanded settings.
func TestNoFetchedSecretInOutput(t *testing.T) {
	older, _ := publishHome(t)
	body := `[calendar]
enabled = true

[[calendar.ical]]
name = "Personal"
url = "https://example.com/$(echo s3cret).ics"

[[calendar.plugin]]
name = "work"
settings = { token = "$(echo s3cret)" }

[[publish]]
name = "mark"
command = ["` + fakePlugin(t, filepath.Join(t.TempDir(), "calls")) + `"]
settings = { pat = "$(echo s3cret)" }
`
	if err := os.MkdirAll(filepath.Dir(config.Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	// What each value expands to; none may appear.
	leaks := []string{"example.com/s3cret.ics", `"s3cret"`, `'s3cret'`, "= s3cret"}

	var out bytes.Buffer
	if err := printConfig(&out); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.Path())
	if err != nil {
		t.Fatal(err)
	}
	shown, _ := json.Marshal(cfg.AsWritten()) // what GetConfig hands the frontend
	var dry, note bytes.Buffer
	if err := publishSessions(context.Background(), &dry, &note, []string{older}, "", nil, true, false); err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{"tomoe config": out.String(), "GetConfig": string(shown), "--dry-run": dry.String()} {
		for _, leak := range leaks {
			if strings.Contains(text, leak) {
				t.Errorf("%s shows %s:\n%s", what, leak, text)
			}
		}
		if !strings.Contains(text, "$(echo s3cret)") {
			t.Errorf("%s lost the reference:\n%s", what, text)
		}
	}
	if !strings.Contains(note.String(), "Settings are shown as written") {
		t.Errorf("--dry-run doesn't say the real request is expanded: %q", note.String())
	}
	if cfg.Calendar.ICal[0].URL != "https://example.com/s3cret.ics" {
		t.Errorf("the config in use = %q, want the expanded URL", cfg.Calendar.ICal[0].URL)
	}
}
