package publish

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/publish"
)

// recorder is an in-process publisher that remembers what it was sent.
type recorder struct {
	mu      sync.Mutex
	pushes  []publish.Transcript
	prevs   []*publish.Receipt
	removed []publish.Receipt
	fail    error
}

func (r *recorder) Publish(_ context.Context, t publish.Transcript, prev *publish.Receipt) (publish.Receipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return publish.Receipt{}, r.fail
	}
	r.pushes = append(r.pushes, t)
	r.prevs = append(r.prevs, prev)
	return publish.Receipt{ID: t.SessionID + "-copy", Revision: strconv.Itoa(len(r.pushes)), Message: "ok"}, nil
}

func (r *recorder) Unpublish(_ context.Context, rec publish.Receipt) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removed = append(r.removed, rec)
	return r.fail
}

// sendOnly can't take anything back.
type sendOnly struct{}

func (sendOnly) Publish(_ context.Context, t publish.Transcript, _ *publish.Receipt) (publish.Receipt, error) {
	return publish.Receipt{ID: "kept"}, nil
}

// savedSession stores sess under a new sessions folder and returns it.
func savedSession(t *testing.T, sess *session.Session) string {
	t.Helper()
	dir := t.TempDir()
	if err := session.NewStore(dir).Save(sess); err != nil {
		t.Fatal(err)
	}
	return dir
}

func newRunner(t *testing.T, sessions string, targets ...Target) *Runner {
	t.Helper()
	for i := range targets {
		if targets[i].Timeout == 0 {
			targets[i].Timeout = 10 * time.Second
		}
	}
	return &Runner{Targets: targets, SessionsDir: sessions, Receipts: NewReceipts(t.TempDir())}
}

func TestRunnerPublishKeepsReceiptsAndHandsThemBack(t *testing.T) {
	sess := syntheticSession()
	rec := &recorder{}
	r := newRunner(t, savedSession(t, sess), Target{Name: "wiki", Publisher: rec})

	for push := 1; push <= 2; push++ {
		results, err := r.Publish(context.Background(), sess.ID[:8], r.Targets, push == 2) // a prefix will do
		if err != nil {
			t.Fatal(err)
		}
		if len(results) != 1 || results[0].Err != nil {
			t.Fatalf("push %d: %+v", push, results)
		}
		if got := results[0].Replaced; got != (push == 2) {
			t.Errorf("push %d: Replaced = %v", push, got)
		}
		kept, err := r.Receipts.Load(sess.ID, "wiki")
		if err != nil || kept == nil {
			t.Fatalf("push %d: no receipt kept (%v)", push, err)
		}
		if kept.ID != sess.ID+"-copy" || kept.Publisher != "wiki" || kept.SessionID != sess.ID || kept.PublishedAt.IsZero() {
			t.Errorf("push %d: receipt = %+v", push, kept)
		}
	}
	if rec.prevs[0] != nil {
		t.Errorf("the first push got prev %+v, want nil", rec.prevs[0])
	}
	if rec.prevs[1] == nil || rec.prevs[1].Revision != "1" {
		t.Errorf("the second push got prev %+v, want the first receipt", rec.prevs[1])
	}
	if rec.pushes[0].Title != sess.Title || len(rec.pushes[0].Segments) != 4 {
		t.Errorf("pushed transcript = %+v", rec.pushes[0])
	}

	// Without replace, an unchanged session sent before is up to date:
	// nothing is sent.
	results, err := r.Publish(context.Background(), sess.ID, r.Targets, false)
	if err != nil {
		t.Fatal(err)
	}
	if res := results[0]; !res.UpToDate || res.Err != nil || len(rec.pushes) != 2 || res.Receipt.ID != sess.ID+"-copy" {
		t.Errorf("an unchanged push without replace: %+v, %d pushes", res, len(rec.pushes))
	}
	if d := Describe(results[0]); !strings.HasPrefix(d, `up to date: "`+sess.Title+`" was sent on `) {
		t.Errorf("Describe = %q", d)
	}

	// Changed since (a rename), it needs replace.
	sess.Title, sess.TitleSet = "Renamed", true
	if err := session.NewStore(r.SessionsDir).Save(sess); err != nil {
		t.Fatal(err)
	}
	results, _ = r.Publish(context.Background(), sess.ID, r.Targets, false)
	if !errors.Is(results[0].Err, ErrAlreadySent) || len(rec.pushes) != 2 {
		t.Errorf("a changed push without replace: %v, %d pushes", results[0].Err, len(rec.pushes))
	}
	if d := Describe(results[0]); !strings.HasPrefix(d, "not sent: already sent on ") || !strings.HasSuffix(d, "(id "+sess.ID+"-copy), and it has changed since") {
		t.Errorf("Describe = %q", d)
	}
	results, _ = r.Publish(context.Background(), sess.ID, r.Targets, true)
	if res := results[0]; res.Err != nil || !res.Replaced || len(rec.pushes) != 3 || rec.pushes[2].Title != "Renamed" {
		t.Errorf("a changed push with replace: %+v, %d pushes", res, len(rec.pushes))
	}
	if kept, _ := r.Receipts.Load(sess.ID, "wiki"); kept == nil || kept.Digest != Digest(rec.pushes[2]) {
		t.Errorf("the receipt should carry the digest of what was sent: %+v", kept)
	}
}

func TestRunnerPublishFailures(t *testing.T) {
	sess := syntheticSession()
	failing := &recorder{fail: errors.New("service down")}
	r := newRunner(t, savedSession(t, sess), Target{Name: "down", Publisher: failing}, Target{Name: "up", Publisher: &recorder{}})

	results, err := r.Publish(context.Background(), sess.ID, r.Targets, false)
	if err != nil {
		t.Fatal(err)
	}
	if results[0].Err == nil || results[1].Err != nil {
		t.Errorf("one failing target shouldn't stop the other: %+v", results)
	}
	if kept, _ := r.Receipts.Load(sess.ID, "down"); kept != nil {
		t.Errorf("a failed push kept a receipt: %+v", kept)
	}
	if Describe(results[0]) != "not sent: service down" {
		t.Errorf("Describe = %q", Describe(results[0]))
	}

	if _, err := r.Publish(context.Background(), "no-such-session", r.Targets, false); err == nil {
		t.Error("an unknown session should be an error")
	}

	empty := &session.Session{ID: "1c000000-0000-4000-8000-000000000002", Title: "Quiet", CreatedAt: time.Now()}
	r2 := newRunner(t, savedSession(t, empty), Target{Name: "wiki", Publisher: &recorder{}})
	results, err = r2.Publish(context.Background(), empty.ID, r2.Targets, false)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(results[0].Err, ErrNothingSaid) {
		t.Errorf("an empty session: %v, want ErrNothingSaid", results[0].Err)
	}
}

func TestRunnerUnpublish(t *testing.T) {
	sess := syntheticSession()
	rec := &recorder{}
	r := newRunner(t, savedSession(t, sess), Target{Name: "wiki", Publisher: rec}, Target{Name: "kept", Publisher: sendOnly{}}, Target{Name: "never", Publisher: &recorder{}})
	if _, err := r.Publish(context.Background(), sess.ID, r.Targets[:2], false); err != nil {
		t.Fatal(err)
	}

	results, err := r.Unpublish(context.Background(), sess.ID, r.Targets)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v, want the two it was sent to", results)
	}
	if results[0].Target != "wiki" || results[0].Err != nil || len(rec.removed) != 1 || rec.removed[0].ID != sess.ID+"-copy" {
		t.Errorf("wiki: %+v, removed %+v", results[0], rec.removed)
	}
	if kept, _ := r.Receipts.Load(sess.ID, "wiki"); kept != nil {
		t.Error("the receipt should be forgotten once deleted")
	}
	if results[1].Target != "kept" || results[1].Err == nil {
		t.Errorf("a publisher that can't delete should say so: %+v", results[1])
	}
	if kept, _ := r.Receipts.Load(sess.ID, "kept"); kept == nil {
		t.Error("a receipt that couldn't be acted on should be kept")
	}
}

func TestRunnerRequestIsWhatWouldBeSent(t *testing.T) {
	sess := syntheticSession()
	target := Target{Name: "wiki", Settings: map[string]any{"space": "MEET"}, Publisher: &recorder{}}
	r := newRunner(t, savedSession(t, sess), target)
	req, err := r.Request(sess.ID, r.Targets[0])
	if err != nil {
		t.Fatal(err)
	}
	if req.Version != 1 || req.Action != "publish" || req.Publisher != "wiki" || req.Settings["space"] != "MEET" ||
		req.Previous != nil || req.Transcript == nil || len(req.Transcript.Segments) != 4 {
		t.Errorf("request = %+v", req)
	}
	if len(target.Publisher.(*recorder).pushes) != 0 {
		t.Error("Request must not push anything")
	}
}

func TestPick(t *testing.T) {
	r := newRunner(t, t.TempDir(), Target{Name: "a"}, Target{Name: "b"}, Target{Name: "c"})
	got, err := r.Pick([]string{"c", "a"})
	if err != nil || len(got) != 2 || got[0].Name != "a" || got[1].Name != "c" {
		t.Errorf("Pick = %+v, %v; want a, c in config order", got, err)
	}
	if all, _ := r.Pick(nil); len(all) != 3 {
		t.Errorf("Pick(nil) = %d targets, want all", len(all))
	}
	if _, err := r.Pick([]string{"a", "zz"}); err == nil || !strings.Contains(err.Error(), `"zz"`) || !strings.Contains(err.Error(), "a, b, c") {
		t.Errorf("Pick(unknown) = %v", err)
	}
}

func TestTargets(t *testing.T) {
	cmd := []string{"/bin/true"}
	got, err := Targets([]config.PublishConfig{{Name: "mark", Command: cmd, Auto: true, TimeoutSeconds: 5}, {Name: "two", Command: cmd}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].Auto || got[0].Timeout != 5*time.Second || got[1].Timeout != DefaultTimeout {
		t.Errorf("Targets = %+v", got)
	}
	for name, cfgs := range map[string][]config.PublishConfig{
		"bad name":     {{Name: "../mark", Command: cmd}},
		"no name":      {{Command: cmd}},
		"twice":        {{Name: "mark", Command: cmd}, {Name: "mark", Command: cmd}},
		"no command":   {{Name: "not-installed-anywhere"}},
		"unknown kind": {{Name: "mark", Kind: "carrier-pigeon"}},
	} {
		if _, err := Targets(cfgs, nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestPushesOfOneSessionToOneTargetTakeTurns(t *testing.T) {
	sess := syntheticSession()
	rec := &recorder{}
	r := newRunner(t, savedSession(t, sess), Target{Name: "wiki", Publisher: rec})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = r.Publish(context.Background(), sess.ID, r.Targets, false)
		}()
	}
	wg.Wait()
	if len(rec.pushes) != 1 {
		t.Errorf("4 concurrent pushes sent the session %d times; want once", len(rec.pushes))
	}
}

// isolate points Tomoe's config, data and state at a temporary home, so
// Auto never reads the real ones.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	return home
}

func TestAuto(t *testing.T) {
	isolate(t)
	sess := syntheticSession()
	if err := session.NewStore(config.SessionDir()).Save(sess); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(t.TempDir(), "ran")
	plugin := fakeExec(t, `cat > "`+ran+`-$1"; echo '{"version":1,"receipt":{"id":"t-auto","message":"uploaded"}}'`)
	cfg := config.DefaultConfig()
	cfg.Publish = []config.PublishConfig{
		{Name: "auto", Command: []string{plugin, "auto"}, Auto: true},
		{Name: "manual", Command: []string{plugin, "manual"}},
	}
	if err := config.Save(cfg, config.Path()); err != nil {
		t.Fatal(err)
	}

	log := &syncBuffer{}
	Auto(context.Background(), sess.ID, log)
	Auto(context.Background(), sess.ID, log) // saved again: not sent again
	sess.Title, sess.TitleSet = "Renamed", true
	if err := session.NewStore(config.SessionDir()).Save(sess); err != nil {
		t.Fatal(err)
	}
	Auto(context.Background(), sess.ID, log) // changed: still not sent again

	if _, err := os.Stat(ran + "-auto"); err != nil {
		t.Errorf("the auto publisher didn't run: %v (log %q)", err, log.String())
	}
	if _, err := os.Stat(ran + "-manual"); err == nil {
		t.Error("a publisher without auto = true ran")
	}
	kept, err := NewReceipts(DefaultReceiptDir()).Load(sess.ID, "auto")
	if err != nil || kept == nil || kept.ID != "t-auto" {
		t.Errorf("auto receipt = %+v, %v", kept, err)
	}
	if !strings.Contains(log.String(), `publish auto: session `+sess.ID+`: sent "Teams Meeting 2026-11-13 09:30" (id t-auto): uploaded`) ||
		!strings.Contains(log.String(), `publish auto: session `+sess.ID+`: up to date: `) ||
		!strings.Contains(log.String(), `publish auto: session `+sess.ID+`: not sent: already sent on `) {
		t.Errorf("log = %q", log.String())
	}
	if data, _ := os.ReadFile(ran + "-auto"); strings.Count(string(data), `"action":"publish"`) != 1 {
		t.Errorf("the auto publisher ran %d times; want once", strings.Count(string(data), `"action":"publish"`))
	}
	data, _ := os.ReadFile(filepath.Join(config.SessionDir(), sess.ID, "session.json"))
	if len(data) == 0 {
		t.Error("the session must be left as it was")
	}
}

func TestAutoWithNothingConfigured(t *testing.T) {
	isolate(t)
	log := &syncBuffer{}
	Auto(context.Background(), "whatever", log) // no config.toml at all
	if err := config.Save(config.DefaultConfig(), config.Path()); err != nil {
		t.Fatal(err)
	}
	Auto(context.Background(), "whatever", log) // a config with no [[publish]]
	if log.String() != "" {
		t.Errorf("nothing configured should log nothing, got %q", log.String())
	}
}

func TestConfigKeepsPublishEntries(t *testing.T) {
	isolate(t)
	cfg := config.DefaultConfig()
	cfg.Publish = []config.PublishConfig{{
		Name: "mark", Command: []string{"/opt/tomoe-mark/bin/tomoe-mark"}, Auto: true, TimeoutSeconds: 60,
		Settings: map[string]any{"you_name": "Robin Vale", "profile": "tomoe"},
	}}
	if err := config.Save(cfg, config.Path()); err != nil {
		t.Fatal(err)
	}
	back, err := config.Load(config.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Publish) != 1 || back.Publish[0].Name != "mark" || !back.Publish[0].Auto || back.Publish[0].TimeoutSeconds != 60 ||
		back.Publish[0].Settings["you_name"] != "Robin Vale" || back.Publish[0].Command[0] != "/opt/tomoe-mark/bin/tomoe-mark" {
		t.Errorf("after a save and load: %+v", back.Publish)
	}

	// No entries: nothing written for them.
	if err := config.Save(config.DefaultConfig(), config.Path()); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(config.Path())
	if strings.Contains(string(data), "publish") {
		t.Errorf("a config with no publishers mentions them:\n%s", data)
	}
}

func TestFindPlugin(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", t.TempDir()) // nothing on PATH
	exe := filepath.Join(bin, "tomoe")
	executable = func() (string, error) { return exe, nil }
	defer func() { executable = os.Executable }()

	if _, err := FindPlugin("mark"); err == nil || !strings.Contains(err.Error(), filepath.Join(bin, "plugins", "tomoe-mark")) {
		t.Errorf("nothing installed: %v", err)
	}

	// Beside the executable, then in its plugins folder, which wins.
	write := func(path string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "tomoe-mark"), 0o755)
	if got, err := FindPlugin("mark"); err != nil || got != filepath.Join(bin, "tomoe-mark") {
		t.Errorf("beside the executable: %q, %v", got, err)
	}
	write(filepath.Join(bin, "plugins", "tomoe-mark"), 0o755)
	if got, _ := FindPlugin("mark"); got != filepath.Join(bin, "plugins", "tomoe-mark") {
		t.Errorf("plugins folder: %q", got)
	}
	write(filepath.Join(bin, "plugins", "tomoe-wiki"), 0o644) // not executable: skipped

	// Then PATH.
	onPath := t.TempDir()
	write(filepath.Join(onPath, "tomoe-wiki"), 0o755)
	t.Setenv("PATH", onPath)
	if got, err := FindPlugin("wiki"); err != nil || got != filepath.Join(onPath, "tomoe-wiki") {
		t.Errorf("on PATH: %q, %v", got, err)
	}

	// A [[publish]] entry with no command runs what was found.
	targets, err := Targets([]config.PublishConfig{{Name: "mark"}}, nil)
	if err != nil || targets[0].Publisher.(*command).argv[0] != filepath.Join(bin, "plugins", "tomoe-mark") {
		t.Errorf("Targets without a command: %+v, %v", targets, err)
	}
}
