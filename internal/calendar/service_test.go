package calendar

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// mockEnricher records the MatchInput it received and returns a canned
// event or error: exactly the shape an external embedder would supply.
type mockEnricher struct {
	mu    sync.Mutex
	got   calendar.MatchInput
	event *calendar.Event
	err   error
	calls int
}

func (m *mockEnricher) Enrich(_ context.Context, in calendar.MatchInput) (*calendar.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.got = in
	if m.event == nil {
		return nil, m.err
	}
	ev := *m.event
	return &ev, m.err
}

// mockResolver records the events it sees and optionally renames their
// participants.
type mockResolver struct {
	got    []*calendar.Event
	err    error
	rename map[string]string
}

func (m *mockResolver) ResolveParticipants(_ context.Context, ev *calendar.Event) error {
	m.got = append(m.got, ev)
	if m.err != nil {
		return m.err
	}
	if ev.Organizer != nil {
		if to, ok := m.rename[ev.Organizer.Name]; ok {
			ev.Organizer.Name = to
		}
	}
	for i := range ev.Participants {
		if to, ok := m.rename[ev.Participants[i].Name]; ok {
			ev.Participants[i].Name = to
		}
	}
	return nil
}

var (
	_ calendar.Enricher            = (*mockEnricher)(nil)
	_ calendar.ParticipantResolver = (*mockResolver)(nil)
)

func newTestService(t *testing.T, e calendar.Enricher) *Service {
	t.Helper()
	s := NewService(NewStore(t.TempDir()), io.Discard)
	s.SetEnricher(e)
	return s
}

func TestMatchSessionPassesInputAndCaches(t *testing.T) {
	start := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	sess := &session.Session{
		ID: "sess-1", Platform: "Meet", CreatedAt: start, EndedAt: start.Add(30 * time.Minute),
		Segments: []session.Segment{
			{Speaker: "You", Text: "Shall we start?"},
			{Speaker: "Person 2", Text: "gone", Status: session.StatusRemoved},
			{Speaker: "Person 2", Text: "Yes."},
		},
	}
	m := &mockEnricher{event: &calendar.Event{Title: "Q3 review", StartTime: start}}
	s := newTestService(t, m)

	ev := s.MatchSession(context.Background(), sess, "Q3 review — Chrome — https://meet.google.com/abc-defg-hij")
	if ev == nil || ev.Title != "Q3 review" {
		t.Fatalf("MatchSession = %+v", ev)
	}
	if m.got.SessionID != "sess-1" || m.got.Platform != "Meet" || !m.got.StartTime.Equal(start) {
		t.Errorf("MatchInput = %+v", m.got)
	}
	if m.got.MeetingURL != "https://meet.google.com/abc-defg-hij" || m.got.WindowTitle == "" {
		t.Errorf("MatchInput URL %q, window title %q", m.got.MeetingURL, m.got.WindowTitle)
	}
	if m.got.Transcript != "You: Shall we start?\nPerson 2: Yes." {
		t.Errorf("MatchInput.Transcript = %q", m.got.Transcript)
	}
	cached, err := s.Matches().Load("sess-1")
	if err != nil || cached == nil || cached.CalendarEvent == nil || cached.CalendarEvent.Title != "Q3 review" {
		t.Fatalf("cached = %+v, %v", cached, err)
	}
	if cached.MeetingURL != "https://meet.google.com/abc-defg-hij" {
		t.Errorf("cached MeetingURL = %q", cached.MeetingURL)
	}
	if got := s.Matched("sess-1"); got == nil || got.Title != "Q3 review" {
		t.Errorf("Matched = %+v", got)
	}
}

func TestMatchCachePermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "calendar")
	s := NewService(NewStore(dir), io.Discard)
	s.SetEnricher(&mockEnricher{event: &calendar.Event{Title: "T"}})
	s.MatchSession(context.Background(), &session.Session{ID: "s1", CreatedAt: time.Now()}, "")
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "s1.json"): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", path, got, want)
		}
	}
}

func TestMatchToleratesEnricherErrors(t *testing.T) {
	s := newTestService(t, &mockEnricher{err: errors.New("network gone")})
	if ev := s.MatchSession(context.Background(), &session.Session{ID: "sess-2", CreatedAt: time.Now()}, "t"); ev != nil {
		t.Errorf("MatchSession = %+v, want nil", ev)
	}
	// The attempt is recorded (with its window title, for Rematch).
	cached, err := s.Matches().Load("sess-2")
	if err != nil || cached == nil || cached.CalendarEvent != nil || cached.WindowTitle != "t" {
		t.Errorf("cached = %+v, %v", cached, err)
	}
}

func TestMatchWithoutEnricherDoesNothing(t *testing.T) {
	s := NewService(NewStore(t.TempDir()), io.Discard)
	s.MatchSession(context.Background(), &session.Session{ID: "sess-3", CreatedAt: time.Now()}, "title")
	if cached, _ := s.Matches().Load("sess-3"); cached != nil {
		t.Errorf("no entry should be written without an enricher; got %+v", cached)
	}
	if s.Enabled() {
		t.Error("Enabled without an enricher")
	}
	// A nil Service is safe everywhere a caller might hold one.
	var nilService *Service
	nilService.MatchLater(context.Background(), &session.Session{ID: "x"}, "")()
	if nilService.Matched("x") != nil || nilService.Matches() != nil {
		t.Error("nil Service returned something")
	}
	nilService.Forget("x")
}

func TestSetEnricherSwaps(t *testing.T) {
	first, second := &mockEnricher{}, &mockEnricher{}
	s := newTestService(t, first)
	s.MatchSession(context.Background(), &session.Session{ID: "s-1"}, "")
	s.SetEnricher(second)
	s.MatchSession(context.Background(), &session.Session{ID: "s-2"}, "")
	if first.calls != 1 || second.calls != 1 {
		t.Errorf("calls: first %d, second %d", first.calls, second.calls)
	}
}

func TestConfigureKeepsAnEmbeddersEnricher(t *testing.T) {
	own := &mockEnricher{}
	s := newTestService(t, own)
	s.Configure(config.CalendarConfig{Enabled: true, Providers: []string{"ical"}, ICal: []config.ICalConfig{{Name: "x", URL: "https://example.com/x.ics"}}})
	s.MatchSession(context.Background(), &session.Session{ID: "s-1"}, "")
	if own.calls != 1 {
		t.Errorf("the embedder's enricher was replaced")
	}

	built := NewService(NewStore(t.TempDir()), io.Discard)
	built.Configure(config.CalendarConfig{Enabled: true, Providers: []string{"ical"}, ICal: []config.ICalConfig{{Name: "x", URL: "https://example.com/x.ics"}}})
	if !built.Enabled() {
		t.Error("an ICS entry didn't make an enricher")
	}
	off := NewService(NewStore(t.TempDir()), io.Discard)
	off.Configure(config.CalendarConfig{Enabled: false, ICal: []config.ICalConfig{{Name: "x", URL: "https://example.com/x.ics"}}})
	if off.Enabled() {
		t.Error("calendar off still made an enricher")
	}
}

func TestMatchLater(t *testing.T) {
	m := &mockEnricher{event: &calendar.Event{Title: "T"}}
	s := newTestService(t, m)
	sess := &session.Session{ID: "s-1", Segments: []session.Segment{{Text: "before"}}}
	wait := s.MatchLater(context.Background(), sess, "")
	sess.Segments[0].Text = "after" // changing the session afterwards doesn't race the match
	wait()
	if m.got.Transcript != "before" || s.Matched("s-1") == nil {
		t.Errorf("transcript %q, matched %+v", m.got.Transcript, s.Matched("s-1"))
	}
}

func TestRematchKeepsAMatch(t *testing.T) {
	m := &mockEnricher{event: &calendar.Event{Title: "First"}}
	s := newTestService(t, m)
	sess := &session.Session{ID: "s-1"}
	s.MatchSession(context.Background(), sess, "window")
	m.event = &calendar.Event{Title: "Second"}
	s.Rematch(context.Background(), sess)
	if m.calls != 1 || s.Matched("s-1").Title != "First" {
		t.Errorf("a match was redone: calls %d, %+v", m.calls, s.Matched("s-1"))
	}

	// No match yet: tried again, with the window title recorded the first time.
	miss := &mockEnricher{}
	s = newTestService(t, miss)
	s.MatchSession(context.Background(), sess, "window")
	miss.event = &calendar.Event{Title: "Now"}
	s.Rematch(context.Background(), sess)
	if miss.calls != 2 || miss.got.WindowTitle != "window" || s.Matched("s-1") == nil {
		t.Errorf("calls %d, window %q, matched %+v", miss.calls, miss.got.WindowTitle, s.Matched("s-1"))
	}
}

func TestForget(t *testing.T) {
	s := newTestService(t, &mockEnricher{event: &calendar.Event{Title: "T"}})
	s.MatchSession(context.Background(), &session.Session{ID: "s-1"}, "")
	s.Forget("s-1")
	if s.Matched("s-1") != nil {
		t.Error("still matched after Forget")
	}
	if _, err := os.Stat(filepath.Join(s.Matches().Dir(), "s-1.json")); !os.IsNotExist(err) {
		t.Errorf("cache file left behind: %v", err)
	}
}

func TestStoreRefusesPathsAsIDs(t *testing.T) {
	st := NewStore(t.TempDir())
	for _, id := range []string{"../x", "a/b", ".hidden", ""} {
		if err := st.Save(&CachedMatch{SessionID: id}); err == nil {
			t.Errorf("Save(%q) accepted", id)
		}
		if _, err := st.Load(id); err == nil {
			t.Errorf("Load(%q) accepted", id)
		}
	}
}

func TestParticipantResolver(t *testing.T) {
	ev := &calendar.Event{
		Title:        "T",
		Organizer:    &calendar.Participant{Name: "Ada"},
		Participants: []calendar.Participant{{Name: "Ada"}, {Name: "Alan"}},
	}
	r := &mockResolver{rename: map[string]string{"Ada": "Ada Lovelace", "Alan": "Alan Turing"}}
	s := newTestService(t, &mockEnricher{event: ev})
	s.SetParticipantResolver(r)
	got := s.MatchSession(context.Background(), &session.Session{ID: "r1"}, "")
	if len(r.got) != 1 || got.Organizer.Name != "Ada Lovelace" || got.Participants[1].Name != "Alan Turing" {
		t.Errorf("resolved event = %+v", got)
	}
	if cached := s.Matched("r1"); cached.Participants[1].Name != "Alan Turing" {
		t.Errorf("cached event wasn't the resolved one: %+v", cached)
	}

	// Not run without a match.
	r = &mockResolver{}
	s = newTestService(t, &mockEnricher{})
	s.SetParticipantResolver(r)
	s.MatchSession(context.Background(), &session.Session{ID: "r2"}, "")
	if len(r.got) != 0 {
		t.Errorf("resolver ran without a match")
	}

	// A failing resolver leaves the event as the enricher made it.
	s = newTestService(t, &mockEnricher{event: &calendar.Event{Title: "T"}})
	s.SetParticipantResolver(&mockResolver{err: errors.New("directory down")})
	if got := s.MatchSession(context.Background(), &session.Session{ID: "r3"}, ""); got == nil || got.Title != "T" {
		t.Errorf("event after a failing resolver = %+v", got)
	}
}
