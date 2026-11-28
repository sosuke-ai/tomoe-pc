package calendar

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // the tests' zone, wherever they run

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// Every name, address and meeting in these tests is made up.

var toronto = func() *time.Location {
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		panic(err)
	}
	return loc
}()

// fakeClock is a settable clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

// at is 2026-11-28 (a Saturday) at hh:mm in Toronto.
func at(hh, mm int) time.Time { return time.Date(2026, 11, 28, hh, mm, 0, 0, toronto) }

// syncLog is a log the service can write while the test reads it.
type syncLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// fakePlugin is a calendar source plug-in script in its own folder: it
// saves each request, counts its runs, and answers with answer.json,
// exiting with the status in exit (if any) after sleeping for delay (if
// any) and copying stderr to its standard error.
type fakePlugin struct {
	t    *testing.T
	dir  string
	path string
}

func newFakePlugin(t *testing.T) *fakePlugin {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "tomoe-calendar-fake")
	script := `#!/bin/sh
DIR=` + dir + `
cat > "$DIR/request.json"
echo run >> "$DIR/calls"
if [ -f "$DIR/delay" ]; then sleep "$(cat "$DIR/delay")"; fi
if [ -f "$DIR/stderr" ]; then cat "$DIR/stderr" >&2; fi
if [ -f "$DIR/answer.json" ]; then cat "$DIR/answer.json"; fi
if [ -f "$DIR/exit" ]; then exit "$(cat "$DIR/exit")"; fi
exit 0
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &fakePlugin{t: t, dir: dir, path: path}
}

func (f *fakePlugin) write(name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(body), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// answer makes the plug-in answer with events.
func (f *fakePlugin) answer(events ...map[string]any) {
	f.t.Helper()
	if events == nil {
		events = []map[string]any{}
	}
	data, err := json.Marshal(map[string]any{"version": 1, "events": events})
	if err != nil {
		f.t.Fatal(err)
	}
	f.write("answer.json", string(data))
}

func (f *fakePlugin) calls() int {
	data, _ := os.ReadFile(filepath.Join(f.dir, "calls"))
	return strings.Count(string(data), "run")
}

func (f *fakePlugin) request() calendar.Request {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, "request.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	var req calendar.Request
	if err := json.Unmarshal(data, &req); err != nil {
		f.t.Fatal(err)
	}
	return req
}

// event is one synthetic event on 2026-11-28 from hh:mm, lasting 30 minutes.
func event(title string, hh, mm int, extra map[string]any) map[string]any {
	ev := map[string]any{
		"event_id":   "id-" + strings.ReplaceAll(title, " ", "-"),
		"title":      title,
		"start_time": at(hh, mm).Format(time.RFC3339),
		"end_time":   at(hh, mm).Add(30 * time.Minute).Format(time.RFC3339),
	}
	for k, v := range extra {
		ev[k] = v
	}
	return ev
}

// pluginService is a Service on fake time, with one plug-in source per
// entry and its caches in temporary folders.
func pluginService(t *testing.T, clk *fakeClock, days *DayCache, entries ...config.CalendarPluginConfig) (*Service, *syncLog) {
	t.Helper()
	log := &syncLog{}
	s := NewService(NewStore(t.TempDir()), log)
	if days == nil {
		days = NewDayCache(t.TempDir())
	}
	s.days = days
	s.clock = clock{now: clk.now, loc: toronto}
	s.Configure(config.CalendarConfig{Enabled: true, MatchStartWindowMinutes: 15, MatchScoreThreshold: 25, KeepDays: 7, Plugins: entries})
	return s, log
}

func entry(name string, f *fakePlugin) config.CalendarPluginConfig {
	return config.CalendarPluginConfig{Name: name, Command: f.path, TimeoutSeconds: 10}
}

func TestPluginRequestAndDecode(t *testing.T) {
	f := newFakePlugin(t)
	f.answer(event("Analytical engines", 10, 0, map[string]any{
		"status":      "Confirmed",
		"platform":    "Teams",
		"meeting_url": "https://teams.microsoft.com/l/meetup-join/abc",
		"organizer":   map[string]any{"name": "Ada Lovelace", "email": "ada@example.com"},
		"participants": []map[string]any{
			{"name": "Ada Lovelace", "email": "ada@example.com", "response_status": "accepted", "is_organizer": true},
			{"name": "Alan Turing", "email": "alan@example.com", "response_status": "tentative"},
		},
		"source": "spoofed", "provider": "spoofed", "match_score": 99,
		"my_response":       "NeedsAction",
		"some_future_field": true,
	}))
	clk := &fakeClock{t: at(9, 0)}
	e := entry("work", f)
	e.Settings = map[string]any{"agent_id": "agent-7", "plain": "x"} // as config.Load expanded them
	s, _ := pluginService(t, clk, nil, e)

	day, err := s.plugins[0].Ensure(context.Background(), "2026-11-28")
	if err != nil {
		t.Fatal(err)
	}
	req := f.request()
	if req.Version != 1 || req.Action != "events" || req.Source != "work" || req.Date != "2026-11-28" || req.TimeZone != "America/Toronto" {
		t.Errorf("request = %+v", req)
	}
	if req.TimeoutSeconds != 10 {
		t.Errorf("request timeout_seconds = %d, want the entry's 10", req.TimeoutSeconds)
	}
	if !req.From.Equal(at(0, 0)) || !req.To.Equal(at(0, 0).AddDate(0, 0, 1)) {
		t.Errorf("request bounds = %v .. %v", req.From, req.To)
	}
	raw, _ := os.ReadFile(filepath.Join(f.dir, "request.json"))
	if !strings.Contains(string(raw), `"from":"2026-11-28T00:00:00-05:00"`) {
		t.Errorf("from isn't local time with its offset: %s", raw)
	}
	if req.Settings["agent_id"] != "agent-7" || req.Settings["plain"] != "x" {
		t.Errorf("settings = %+v, want them as configured", req.Settings)
	}

	if len(day.Events) != 1 {
		t.Fatalf("events = %+v", day.Events)
	}
	ev := day.Events[0]
	if ev.Title != "Analytical engines" || ev.Status != "confirmed" || ev.Platform != "Teams" || ev.Organizer.Name != "Ada Lovelace" ||
		ev.MyResponse != calendar.ResponseNeedsAction {
		t.Errorf("event = %+v", ev)
	}
	if len(ev.Participants) != 2 || ev.Participants[1].ResponseStatus != "tentative" || !ev.Participants[0].IsOrganizer || ev.ParticipantCount != 2 {
		t.Errorf("participants = %+v (count %d)", ev.Participants, ev.ParticipantCount)
	}
	if ev.Source != "plugin" || ev.Provider != "work" || ev.MatchScore != 0 {
		t.Errorf("Tomoe's own fields weren't Tomoe's: %+v", ev)
	}
	if !ev.StartTime.Equal(at(10, 0)) {
		t.Errorf("start = %v", ev.StartTime)
	}
}

func TestPluginLimits(t *testing.T) {
	f := newFakePlugin(t)
	var events []map[string]any
	// 510 good events, the last 10 of them past the limit.
	for i := range 510 {
		events = append(events, event(fmt.Sprintf("Event %03d", i), 8, 0, map[string]any{
			"start_time": at(8, 0).Add(time.Duration(i) * time.Minute).Format(time.RFC3339),
			"end_time":   at(8, 0).Add(time.Duration(i)*time.Minute + time.Minute).Format(time.RFC3339),
		}))
	}
	var people []map[string]any
	for i := range 520 {
		people = append(people, map[string]any{"name": fmt.Sprintf("Guest %d", i)})
	}
	events[0]["participants"] = people
	events[1]["participant_count"] = 900
	events = append(events,
		map[string]any{"title": "No times"},
		event("", 9, 0, nil), // no title
		event("Two days later", 9, 0, map[string]any{"start_time": at(9, 0).Add(72 * time.Hour).Format(time.RFC3339), "end_time": at(10, 0).Add(72 * time.Hour).Format(time.RFC3339)}),
		event("Ends before it starts", 9, 0, map[string]any{"end_time": at(8, 0).Format(time.RFC3339)}),
		event("No offset", 9, 0, map[string]any{"start_time": "2026-11-28T09:00:00"}),
	)
	f.answer(events...)
	s, log := pluginService(t, &fakeClock{t: at(9, 0)}, nil, entry("work", f))
	day, err := s.plugins[0].Ensure(context.Background(), "2026-11-28")
	if err != nil {
		t.Fatal(err)
	}
	if len(day.Events) != maxEvents {
		t.Errorf("kept %d events, want %d", len(day.Events), maxEvents)
	}
	first := day.Events[0]
	if first.Title != "Event 000" || len(first.Participants) != maxParticipants || first.ParticipantCount != 520 {
		t.Errorf("first event: %q, %d participants, count %d", first.Title, len(first.Participants), first.ParticipantCount)
	}
	if day.Events[1].ParticipantCount != 900 {
		t.Errorf("participant_count = %d, want the source's 900", day.Events[1].ParticipantCount)
	}
	for _, ev := range day.Events {
		if strings.HasPrefix(ev.Title, "Event 50") && ev.Title >= "Event 500" {
			t.Errorf("kept %q past the limit", ev.Title)
		}
	}
	for _, want := range []string{"left out 1 event(s) that don't fit the protocol", "left out 14 event(s)"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log doesn't say %q:\n%s", want, log.String())
		}
	}

	// An answer over 4 MiB is refused whole, and nothing is cached.
	f.write("answer.json", `{"version":1,"events":[],"pad":"`+strings.Repeat("x", maxAnswerBytes)+`"}`)
	if _, err := s.plugins[0].Refresh(context.Background(), "2026-11-29"); err == nil || !strings.Contains(err.Error(), "over 4194304 bytes") {
		t.Errorf("err = %v, want the answer refused", err)
	}
	if d, _ := s.days.Load("work", "2026-11-29"); d != nil {
		t.Error("a refused answer was cached")
	}
}

func TestPluginFailures(t *testing.T) {
	tests := []struct {
		name    string
		answer  string
		stderr  string
		exit    string
		wantErr string
	}{
		{"non-zero exit with error", `{"version":1,"error":"not signed in: run tomoe-calendar-work login"}`, "Traceback...\n", "2",
			"exited with status 2: not signed in: run tomoe-calendar-work login"},
		{"non-zero exit without error", "", "starting\ntoken expired\n", "3", "exited with status 3: token expired"},
		{"error with exit 0", `{"version":1,"error":"quota exceeded"}`, "", "", "quota exceeded"},
		{"no events", `{"version":1}`, "", "", `answered without "events"`},
		{"another version", `{"version":2,"events":[]}`, "", "", "protocol version 2"},
		{"not JSON", "here you go", "", "", "isn't a JSON object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakePlugin(t)
			f.write("answer.json", tt.answer)
			if tt.stderr != "" {
				f.write("stderr", tt.stderr)
			}
			if tt.exit != "" {
				f.write("exit", tt.exit)
			}
			s, log := pluginService(t, &fakeClock{t: at(9, 0)}, nil, entry("work", f))
			_, err := s.plugins[0].Ensure(context.Background(), "2026-11-28")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			if d, _ := s.days.Load("work", "2026-11-28"); d != nil {
				t.Error("a failed answer was cached")
			}
			if !strings.Contains(log.String(), "calendar work: asking for 2026-11-28 failed") {
				t.Errorf("log:\n%s", log.String())
			}
			if tt.stderr != "" && !strings.Contains(log.String(), "calendar work: "+strings.Split(tt.stderr, "\n")[0]) {
				t.Errorf("standard error isn't in the log:\n%s", log.String())
			}
		})
	}
}

func TestPluginTimeoutIsGraceful(t *testing.T) {
	// At timeout_seconds the plug-in gets SIGTERM: one that traps it (to
	// cancel an agent run, say) stops at once; the request it got said
	// how long it had.
	dir := t.TempDir()
	exe := filepath.Join(dir, "tomoe-calendar-slow")
	body := "#!/bin/sh\nDIR=" + dir + "\n" + `trap 'echo cancelled > "$DIR/marker"; exit 1' TERM
cat > "$DIR/request.json"
sleep 30 & wait
`
	if err := os.WriteFile(exe, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	e := config.CalendarPluginConfig{Name: "work", Command: exe, TimeoutSeconds: 1}
	s, _ := pluginService(t, &fakeClock{t: at(9, 0)}, nil, e)
	began := time.Now()
	_, err := s.plugins[0].Ensure(context.Background(), "2026-11-28")
	if err == nil || !strings.Contains(err.Error(), "no answer within 1s") {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if took := time.Since(began); took > 4*time.Second {
		t.Errorf("a plug-in that stops on SIGTERM took %s", took)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "marker")); err != nil || !strings.Contains(string(data), "cancelled") {
		t.Errorf("no SIGTERM: %q, %v", data, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "request.json"))
	if !strings.Contains(string(raw), `"timeout_seconds":1`) {
		t.Errorf("request = %s, want timeout_seconds 1", raw)
	}
	if d, _ := s.days.Load("work", "2026-11-28"); d != nil {
		t.Error("a timed-out request was cached")
	}
}

func TestDayCacheFilesArePrivate(t *testing.T) {
	f := newFakePlugin(t)
	f.answer(event("Analytical engines", 10, 0, nil))
	dir := filepath.Join(t.TempDir(), "days")
	s, _ := pluginService(t, &fakeClock{t: at(9, 0)}, NewDayCache(dir), entry("work", f))
	if _, err := s.plugins[0].Ensure(context.Background(), "2026-11-28"); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{
		dir:                        0o700,
		filepath.Join(dir, "work"): 0o700,
		filepath.Join(dir, "work", "2026-11-28.json"): 0o600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s: mode %o, want %o", path, got, want)
		}
	}
	d, err := s.days.Load("work", "2026-11-28")
	if err != nil || d == nil || d.Source != "work" || !d.FetchedAt.Equal(at(9, 0)) || len(d.Events) != 1 {
		t.Errorf("cached day = %+v, %v", d, err)
	}

	// Cached: not asked again, even by another process's Service.
	other, _ := pluginService(t, &fakeClock{t: at(11, 0)}, NewDayCache(dir), entry("work", f))
	if _, err := other.plugins[0].Ensure(context.Background(), "2026-11-28"); err != nil || f.calls() != 1 {
		t.Errorf("asked again for a cached day: %d calls, %v", f.calls(), err)
	}
	// Names and dates never leave the folder.
	if _, err := s.days.Load("../x", "2026-11-28"); err == nil {
		t.Error("loaded a source named ../x")
	}
	if _, err := s.days.Load("work", "../../x"); err == nil {
		t.Error("loaded a date ../../x")
	}
}

func TestBadPluginEntriesAreLeftOut(t *testing.T) {
	f := newFakePlugin(t)
	t.Setenv("PATH", t.TempDir())
	clk := &fakeClock{t: at(9, 0)}
	s, log := pluginService(t, clk, nil,
		config.CalendarPluginConfig{Name: "../escape", Command: f.path},
		entry("work", f),
		entry("work", f),
		config.CalendarPluginConfig{Name: "missing"}, // no tomoe-calendar-missing anywhere
		config.CalendarPluginConfig{Name: "odd", Kind: "nonesuch"},
	)
	if len(s.plugins) != 1 || s.plugins[0].name != "work" {
		t.Errorf("plugins = %d", len(s.plugins))
	}
	for _, want := range []string{`name "../escape"`, `"work" is configured twice`, "tomoe-calendar-missing isn't installed", `no calendar source kind "nonesuch"`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log doesn't say %q:\n%s", want, log.String())
		}
	}
}

func TestDefaultCommandIsFound(t *testing.T) {
	f := newFakePlugin(t) // tomoe-calendar-fake
	t.Setenv("PATH", f.dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	f.answer()
	s, _ := pluginService(t, &fakeClock{t: at(9, 0)}, nil, config.CalendarPluginConfig{Name: "fake"})
	if len(s.plugins) != 1 {
		t.Fatal("tomoe-calendar-fake on PATH wasn't used")
	}
	if _, err := s.plugins[0].Ensure(context.Background(), "2026-11-28"); err != nil || f.calls() != 1 {
		t.Errorf("Ensure: %v, %d calls", err, f.calls())
	}
}

// meeting is a recorded session that started at start.
func meeting(id string, start time.Time) *session.Session {
	return &session.Session{ID: id, Platform: "Teams", CreatedAt: start, EndedAt: start.Add(25 * time.Minute)}
}

func TestMatchFetchesTheMeetingsDay(t *testing.T) {
	f := newFakePlugin(t)
	f.answer(event("Analytical engines", 10, 0, map[string]any{"platform": "Teams"}))
	// A recording from yesterday, saved (or re-matched) today: its day
	// isn't cached, so it is asked for.
	clk := &fakeClock{t: at(9, 0).AddDate(0, 0, 1)}
	s, _ := pluginService(t, clk, nil, entry("work", f))
	ev := s.MatchSession(context.Background(), meeting("s1", at(10, 2)), "")
	if ev == nil || ev.Title != "Analytical engines" || ev.Provider != "work" {
		t.Fatalf("match = %+v", ev)
	}
	if req := f.request(); req.Date != "2026-11-28" {
		t.Errorf("asked for %s, want the meeting's day", req.Date)
	}
	if s.Matched("s1") == nil {
		t.Error("the match wasn't cached")
	}
}

func TestCancelledAndAllDayNeverMatch(t *testing.T) {
	f := newFakePlugin(t)
	f.answer(
		event("Cancelled review", 10, 0, map[string]any{"status": "canceled", "platform": "Teams"}),
		event("Out of office", 0, 0, map[string]any{"all_day": true, "end_time": at(0, 0).AddDate(0, 0, 1).Format(time.RFC3339), "platform": "Teams"}),
	)
	e := entry("work", f)
	no := false
	e.RefetchOnMiss = &no
	s, _ := pluginService(t, &fakeClock{t: at(9, 0)}, nil, e)
	if ev := s.MatchSession(context.Background(), meeting("s1", at(10, 0)), ""); ev != nil {
		t.Errorf("matched %+v", ev)
	}
	if ev := s.MatchSession(context.Background(), meeting("s2", at(0, 5)), ""); ev != nil {
		t.Errorf("matched %+v", ev)
	}
	// They are still kept, to be shown.
	day, _ := s.days.Load("work", "2026-11-28")
	if day == nil || len(day.Events) != 2 || day.Events[1].Status != calendar.StatusCancelled {
		t.Errorf("cached day = %+v", day)
	}
}

func TestRefetchOnMiss(t *testing.T) {
	f := newFakePlugin(t)
	f.answer() // nothing on the calendar yet at 9:00
	clk := &fakeClock{t: at(9, 0)}
	s, log := pluginService(t, clk, nil, entry("work", f))
	if _, err := s.plugins[0].Ensure(context.Background(), "2026-11-28"); err != nil {
		t.Fatal(err)
	}

	// A meeting added at 10:00 and recorded at 10:02: the miss asks again.
	f.answer(event("Ad hoc sync", 10, 0, map[string]any{"platform": "Teams"}))
	clk.set(at(10, 30))
	ev := s.MatchSession(context.Background(), meeting("s1", at(10, 2)), "")
	if ev == nil || ev.Title != "Ad hoc sync" || f.calls() != 2 {
		t.Fatalf("match = %+v after %d calls\n%s", ev, f.calls(), log.String())
	}

	// Another miss within the hour doesn't ask again...
	clk.set(at(11, 0))
	if ev := s.MatchSession(context.Background(), meeting("s2", at(10, 45)), ""); ev != nil || f.calls() != 2 {
		t.Errorf("match %+v, %d calls: asked again within the hour", ev, f.calls())
	}
	// ...one after it does, as long as the day was fetched before the
	// meeting started.
	clk.set(at(11, 45))
	s.MatchSession(context.Background(), meeting("s3", at(11, 35)), "")
	if f.calls() != 3 {
		t.Errorf("%d calls: an hour later, a miss should ask again", f.calls())
	}
	// A meeting that started before the day was last fetched: the
	// answer already had it, so asking again can't help.
	clk.set(at(13, 0))
	s.MatchSession(context.Background(), meeting("s4", at(11, 30)), "")
	if f.calls() != 3 {
		t.Errorf("%d calls: asked again for a day fetched after the meeting started", f.calls())
	}

	// refetch_on_miss = false never asks again.
	g := newFakePlugin(t)
	g.answer()
	e := entry("quiet", g)
	no := false
	e.RefetchOnMiss = &no
	q, _ := pluginService(t, &fakeClock{t: at(9, 0)}, nil, e)
	q.MatchSession(context.Background(), meeting("s1", at(8, 0)), "") // fetches the day (missing)
	q.clock.now = func() time.Time { return at(15, 0) }
	q.MatchSession(context.Background(), meeting("s2", at(14, 0)), "")
	if g.calls() != 1 {
		t.Errorf("%d calls with refetch_on_miss off", g.calls())
	}
}

func TestRefetchRateLimitIsShared(t *testing.T) {
	// The hour is per source across processes: the daemon's refetch
	// counts for the app.
	f := newFakePlugin(t)
	f.answer()
	days := NewDayCache(t.TempDir())
	clk := &fakeClock{t: at(9, 0)}
	daemon, _ := pluginService(t, clk, days, entry("work", f))
	app, _ := pluginService(t, clk, days, entry("work", f))
	if _, err := daemon.plugins[0].Ensure(context.Background(), "2026-11-28"); err != nil {
		t.Fatal(err)
	}
	clk.set(at(10, 30))
	daemon.MatchSession(context.Background(), meeting("s1", at(10, 0)), "")
	app.MatchSession(context.Background(), meeting("s2", at(10, 5)), "")
	if f.calls() != 2 {
		t.Errorf("%d calls: the app refetched within the daemon's hour", f.calls())
	}
}

func TestConcurrentFetchesAskOnce(t *testing.T) {
	// The app and the daemon start together: one asks, the other waits
	// for the lock and reads what it got.
	f := newFakePlugin(t)
	f.answer(event("Analytical engines", 10, 0, nil))
	f.write("delay", "0.5")
	days := NewDayCache(t.TempDir())
	clk := &fakeClock{t: at(9, 0)}
	a, _ := pluginService(t, clk, days, entry("work", f))
	b, _ := pluginService(t, clk, days, entry("work", f))
	var wg sync.WaitGroup
	for _, s := range []*Service{a, b, a} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d, err := s.plugins[0].Ensure(context.Background(), "2026-11-28"); err != nil || len(d.Events) != 1 {
				t.Errorf("Ensure = %+v, %v", d, err)
			}
		}()
	}
	wg.Wait()
	if f.calls() != 1 {
		t.Errorf("asked %d times, want once", f.calls())
	}
}

func TestStartFetchesTodayAndAtRollover(t *testing.T) {
	f := newFakePlugin(t)
	f.answer()
	clk := &fakeClock{t: at(23, 58)}
	s, _ := pluginService(t, clk, nil, entry("work", f))
	s.rollover = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	cached := func(date string) bool {
		d, _ := s.days.Load("work", date)
		return d != nil
	}

	s.Start(ctx)
	waitFor("today's fetch", func() bool { return cached("2026-11-28") })
	time.Sleep(100 * time.Millisecond)
	if f.calls() != 1 {
		t.Errorf("%d calls before the day changed", f.calls())
	}
	clk.set(at(0, 1).AddDate(0, 0, 1)) // midnight passes
	waitFor("the next day's fetch", func() bool { return cached("2026-11-29") })
	if req := f.request(); req.Date != "2026-11-29" || f.calls() != 2 {
		t.Errorf("asked for %s, %d calls", req.Date, f.calls())
	}

	// Started again (the app restarted) with today cached: not asked.
	cancel()
	again, _ := pluginService(t, clk, s.days, entry("work", f))
	again.rollover = time.Hour
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	again.Start(ctx2)
	time.Sleep(200 * time.Millisecond)
	if f.calls() != 2 {
		t.Errorf("%d calls: a restart asked again for a cached day", f.calls())
	}
}

func TestDayFetchedBeforeItBeganIsAskedAgain(t *testing.T) {
	f := newFakePlugin(t)
	f.answer()
	days := NewDayCache(t.TempDir())
	// Cached the evening before (say, by `tomoe calendar --date` for
	// tomorrow).
	if err := days.Save(&Day{Source: "work", Date: "2026-11-28", FetchedAt: at(0, 0).Add(-time.Hour), Events: []calendar.Event{}}); err != nil {
		t.Fatal(err)
	}
	s, _ := pluginService(t, &fakeClock{t: at(8, 0)}, days, entry("work", f))
	if _, err := s.plugins[0].Ensure(context.Background(), "2026-11-28"); err != nil || f.calls() != 1 {
		t.Errorf("Ensure: %v, %d calls", err, f.calls())
	}
}

func TestEmbeddersEnricherSkipsPlugins(t *testing.T) {
	f := newFakePlugin(t)
	f.answer()
	s, _ := pluginService(t, &fakeClock{t: at(9, 0)}, nil, entry("work", f))
	s.SetEnricher(&mockEnricher{})
	s.MatchSession(context.Background(), meeting("s1", at(8, 0)), "")
	if f.calls() != 0 {
		t.Errorf("an embedder's enricher still asked the plug-in (%d calls)", f.calls())
	}
}

func TestDayView(t *testing.T) {
	f := newFakePlugin(t)
	f.answer(event("Analytical engines", 10, 0, nil))
	broken := newFakePlugin(t)
	broken.write("exit", "1")
	s, _ := pluginService(t, &fakeClock{t: at(9, 0)}, nil, entry("work", f), entry("broken", broken))
	days, err := s.Day(context.Background(), "2026-11-28", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 2 || days[0].Name != "work" || len(days[0].Events) != 1 || !days[0].Plugin || days[1].Err == nil {
		t.Fatalf("days = %+v", days)
	}
	// Cached now; --refresh asks again.
	if _, err := s.Day(context.Background(), "2026-11-28", false); err != nil || f.calls() != 1 {
		t.Errorf("%d calls without refresh", f.calls())
	}
	if _, err := s.Day(context.Background(), "2026-11-28", true); err != nil || f.calls() != 2 {
		t.Errorf("%d calls with refresh", f.calls())
	}
	if _, err := s.Day(context.Background(), "28/11/2026", false); err == nil {
		t.Error("a bad date was accepted")
	}
}

func TestZoneName(t *testing.T) {
	if got := zoneName(toronto); got != "America/Toronto" {
		t.Errorf("zoneName = %q", got)
	}
	t.Setenv("TZ", "Asia/Dhaka")
	if got := zoneName(time.Local); got != "Asia/Dhaka" {
		t.Errorf("zoneName(Local) with TZ = %q", got)
	}
}

// TestFailingSettingsHelper: a $(command) in one plug-in's settings that
// fails never stops config.Load or a save; that plug-in is left out with
// a log line naming the key (and `tomoe status` says so), and the other
// sources still match.
func TestFailingSettingsHelper(t *testing.T) {
	f := newFakePlugin(t)
	f.answer(event("Analytical engines", 10, 0, map[string]any{"platform": "Teams"}))
	path := filepath.Join(t.TempDir(), "config.toml")
	body := `[calendar]
enabled = true

[[calendar.plugin]]
name = "work"
command = "` + f.path + `"
settings = { token = "$(exit 7)" }

[[calendar.plugin]]
name = "team"
command = "` + f.path + `"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	log := &syncLog{}
	s := NewService(NewStore(t.TempDir()), log)
	s.days = NewDayCache(t.TempDir())
	s.clock = clock{now: (&fakeClock{t: at(9, 0)}).now, loc: toronto}
	s.Configure(cfg.Calendar)
	if len(s.plugins) != 1 || s.plugins[0].name != "team" {
		t.Fatalf("plugins = %d:\n%s", len(s.plugins), log.String())
	}
	if want := `[[calendar.plugin]] "work" left out: couldn't expand calendar.plugin[work].settings.token: $(exit 7) exited 7`; !strings.Contains(log.String(), want) {
		t.Errorf("log doesn't say %q:\n%s", want, log.String())
	}
	if ev := s.MatchSession(context.Background(), meeting("s1", at(10, 2)), ""); ev == nil || ev.Provider != "team" {
		t.Errorf("match = %+v", ev)
	}
	cfg.CheckSettings() // as `tomoe status` does
	status := strings.Join(Describe(cfg.Calendar, s.days), "\n")
	if !strings.Contains(status, "work: plug-in left out: couldn't expand calendar.plugin[work].settings.token") {
		t.Errorf("status:\n%s", status)
	}
}

// TestNestedSettingsReachThePlugin: tables nested in settings (inline or
// as [calendar.plugin.settings] sub-tables) reach the plug-in as JSON
// objects, strings without a $ untouched.
func TestNestedSettingsReachThePlugin(t *testing.T) {
	t.Setenv("TOMOE_TEST_AGENT", "agent-7")
	f := newFakePlugin(t)
	f.answer()
	path := filepath.Join(t.TempDir(), "config.toml")
	body := `[calendar]
enabled = true

[[calendar.plugin]]
name = "work"
command = "` + f.path + `"
settings.parameters = { day = "{date}", agent = "${TOMOE_TEST_AGENT}" }
settings.tags = ["a", "{b}"]

[calendar.plugin.settings.query]
fields = "subject,start,{end}"
limit = 50
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := pluginService(t, &fakeClock{t: at(9, 0)}, nil, cfg.Calendar.Plugins...)
	if _, err := s.plugins[0].Ensure(context.Background(), "2026-11-28"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(f.dir, "request.json"))
	var req struct {
		Settings map[string]any `json:"settings"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"parameters": map[string]any{"day": "{date}", "agent": "agent-7"},
		"tags":       []any{"a", "{b}"},
		"query":      map[string]any{"fields": "subject,start,{end}", "limit": float64(50)},
	}
	if !reflect.DeepEqual(req.Settings, want) {
		t.Errorf("settings the plug-in got:\n%s\nwant %+v", raw, want)
	}
}
