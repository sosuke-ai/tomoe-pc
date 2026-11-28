package calendar

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
)

// fakeProvider returns a canned event list; optionally errors.
type fakeProvider struct {
	name   string
	events []calendar.Event
	err    error
	calls  int
}

func (f *fakeProvider) Name() string { return f.name }
func (f *fakeProvider) ListEvents(_ context.Context, _, _ time.Time) ([]calendar.Event, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.events, nil
}

func defaultCalendarCfg() config.CalendarConfig {
	return config.CalendarConfig{
		Enabled:                 true,
		MatchStartWindowMinutes: 15,
		MatchScoreThreshold:     40,
		CacheTTLSeconds:         300,
	}
}

func TestNewDefaultEnricherRequiresProviders(t *testing.T) {
	_, err := NewDefaultEnricher(defaultCalendarCfg(), nil)
	if err == nil {
		t.Fatal("expected error for zero providers")
	}
}

func TestEnrichReturnsBestMatch(t *testing.T) {
	base := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	fp := &fakeProvider{
		name: "personal",
		events: []calendar.Event{{
			Title:      "Q3 review with Aniel",
			StartTime:  base,
			EndTime:    base.Add(30 * time.Minute),
			MeetingURL: "https://meet.google.com/abc-defg-hij",
		}},
	}
	en, err := NewDefaultEnricher(defaultCalendarCfg(), []Provider{fp})
	if err != nil {
		t.Fatal(err)
	}
	got, err := en.Enrich(context.Background(), calendar.MatchInput{
		SessionID:  "s-1",
		StartTime:  base.Add(2 * time.Minute),
		Platform:   "Meet",
		MeetingURL: "https://meet.google.com/abc-defg-hij",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("expected a match")
	}
	if got.Title != "Q3 review with Aniel" {
		t.Errorf("Title = %q", got.Title)
	}
	if got.Provider != "personal" {
		t.Errorf("Provider = %q, want %q", got.Provider, "personal")
	}
	if got.MatchScore < 40 {
		t.Errorf("MatchScore = %d, want ≥ 40", got.MatchScore)
	}
	if got.MatchedAt.IsZero() {
		t.Error("MatchedAt should be set")
	}
}

func TestEnrichBelowThresholdReturnsNil(t *testing.T) {
	base := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	fp := &fakeProvider{
		name: "personal",
		events: []calendar.Event{{
			Title:     "Some meeting",
			StartTime: base.Add(20 * time.Minute), // outside 15-min window
			EndTime:   base.Add(50 * time.Minute),
		}},
	}
	en, err := NewDefaultEnricher(defaultCalendarCfg(), []Provider{fp})
	if err != nil {
		t.Fatal(err)
	}
	got, err := en.Enrich(context.Background(), calendar.MatchInput{StartTime: base})
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Errorf("expected no match, got %+v", got)
	}
}

func TestEnrichIgnoresProviderErrors(t *testing.T) {
	base := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	good := &fakeProvider{
		name: "good",
		events: []calendar.Event{{
			Title:      "T",
			StartTime:  base,
			EndTime:    base.Add(30 * time.Minute),
			MeetingURL: "https://meet.google.com/xyz",
		}},
	}
	bad := &fakeProvider{name: "bad", err: errors.New("network gone")}
	en, err := NewDefaultEnricher(defaultCalendarCfg(), []Provider{bad, good})
	if err != nil {
		t.Fatal(err)
	}
	// URL match (20) + platform (10) + start-alignment (30) = 60 > threshold 40.
	got, err := en.Enrich(context.Background(), calendar.MatchInput{
		StartTime: base, Platform: "Meet", MeetingURL: "https://meet.google.com/xyz",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Provider != "good" {
		t.Errorf("expected 'good' match despite bad provider error; got %+v", got)
	}
}

func TestEnrichCacheReusesResults(t *testing.T) {
	base := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	fp := &fakeProvider{
		name:   "p",
		events: []calendar.Event{{Title: "T", StartTime: base, EndTime: base.Add(30 * time.Minute)}},
	}
	en, err := NewDefaultEnricher(defaultCalendarCfg(), []Provider{fp})
	if err != nil {
		t.Fatal(err)
	}
	in := calendar.MatchInput{StartTime: base}

	_, _ = en.Enrich(context.Background(), in)
	_, _ = en.Enrich(context.Background(), in)
	_, _ = en.Enrich(context.Background(), in)

	if fp.calls != 1 {
		t.Errorf("expected 1 provider call across 3 Enrichs (cached), got %d", fp.calls)
	}
}

func TestEnrichNilInputSafe(t *testing.T) {
	fp := &fakeProvider{name: "p"}
	en, _ := NewDefaultEnricher(defaultCalendarCfg(), []Provider{fp})
	got, err := en.Enrich(context.Background(), calendar.MatchInput{})
	if err != nil {
		t.Errorf("zero MatchInput should not error: %v", err)
	}
	if got != nil {
		t.Errorf("zero MatchInput should return nil, got %+v", got)
	}
}

func TestEnricherProviderList(t *testing.T) {
	en, _ := NewDefaultEnricher(defaultCalendarCfg(),
		[]Provider{&fakeProvider{name: "a"}, &fakeProvider{name: "b"}})
	got := en.ProviderList()
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("ProviderList = %v, want [a b]", got)
	}
}

func TestEnrichSkipsCancelledAndAllDay(t *testing.T) {
	base := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	fp := &fakeProvider{name: "work", events: []calendar.Event{
		{Title: "Cancelled sync", StartTime: base, EndTime: base.Add(30 * time.Minute), Status: calendar.StatusCancelled, Platform: "Teams"},
		{Title: "Out of office", StartTime: base, EndTime: base.Add(24 * time.Hour), AllDay: true, Platform: "Teams"},
	}}
	en, err := NewDefaultEnricher(defaultCalendarCfg(), []Provider{fp})
	if err != nil {
		t.Fatal(err)
	}
	in := calendar.MatchInput{SessionID: "s", StartTime: base.Add(time.Minute), Platform: "Teams"}
	if ev, err := en.Enrich(context.Background(), in); err != nil || ev != nil {
		t.Fatalf("matched %+v (%v)", ev, err)
	}
	// The same event, confirmed: full start alignment within 2 minutes
	// (30) plus the source's platform (10) reaches the default threshold.
	fp.events[0].Status = calendar.StatusConfirmed
	en, _ = NewDefaultEnricher(defaultCalendarCfg(), []Provider{fp})
	if ev, err := en.Enrich(context.Background(), in); err != nil || ev == nil || ev.Title != "Cancelled sync" || ev.MatchScore != 40 {
		t.Errorf("match = %+v (%v)", ev, err)
	}
}

// Recordings started by hand carry only their times: the rules for
// matching on time alone (by how the recording overlaps the events).
func TestEnrichOnTimeAlone(t *testing.T) {
	base := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return base.Add(time.Duration(minutes) * time.Minute) }
	// ev is a meeting-like event (three people) from minute from to to.
	ev := func(title string, from, to int, extra func(*calendar.Event)) calendar.Event {
		e := calendar.Event{EventID: title, Title: title, StartTime: at(from), EndTime: at(to), ParticipantCount: 3}
		if extra != nil {
			extra(&e)
		}
		return e
	}
	declined := func(e *calendar.Event) { e.MyResponse = calendar.ResponseDeclined }
	teams := func(e *calendar.Event) { e.Platform = "Teams" }
	tests := []struct {
		name     string
		events   []calendar.Event
		from, to int // the recording, in minutes from base
		noEnd    bool
		url, app string
		window   string // the meeting window's title
		want     string // "" for no match
		reason   string
		sources  int // providers the events are split over (1 or 2)
	}{
		{name: "hotkey recording 4 min late into a lone event", events: []calendar.Event{ev("Analytical engines", 0, 30, nil)},
			from: 4, to: 28, want: "Analytical engines", reason: ReasonOnlyEvent},
		{name: "started 12 min into a 30-min event", events: []calendar.Event{ev("Analytical engines", 0, 30, nil)},
			from: 12, to: 31, want: "Analytical engines", reason: ReasonOnlyEvent},
		{name: "started 40 min into a 2-hour workshop", events: []calendar.Event{ev("Workshop", 0, 120, nil)},
			from: 40, to: 115, want: "Workshop", reason: ReasonOnlyEvent},
		{name: "after the event ended", events: []calendar.Event{ev("Analytical engines", 0, 30, nil)}, from: 31, to: 50},
		{name: "two overlapping events", events: []calendar.Event{ev("Engines", 0, 30, nil), ev("Looms", 0, 30, nil)},
			from: 1, to: 29},
		{name: "a declined lone event", events: []calendar.Event{ev("Engines", 0, 30, declined)}, from: 1, to: 29},
		{name: "a declined event matches on its join URL", events: []calendar.Event{ev("Engines", 0, 30, func(e *calendar.Event) {
			declined(e)
			e.MeetingURL = "https://meet.google.com/abc-defg-hij"
		})}, from: 1, to: 29, url: "https://meet.google.com/abc-defg-hij", want: "Engines", reason: ReasonJoinURL},
		{name: "a declined event beside a lone candidate", events: []calendar.Event{ev("Declined", 0, 30, declined), ev("Accepted", 0, 30, nil)},
			from: 1, to: 29, want: "Accepted", reason: ReasonOnlyEvent},
		{name: "cancelled and all-day events don't count", events: []calendar.Event{
			ev("Cancelled", 0, 30, func(e *calendar.Event) { e.Status = calendar.StatusCancelled }),
			ev("Out of office", -15*60, 9*60, func(e *calendar.Event) { e.AllDay = true }),
			ev("Engines", 0, 30, nil)},
			from: 1, to: 29, want: "Engines", reason: ReasonOnlyEvent},
		{name: "the same event from two sources is one event", events: []calendar.Event{ev("Engines", 0, 30, nil), ev("Engines", 0, 30, func(e *calendar.Event) { e.EventID = "other-id" })},
			from: 1, to: 29, want: "Engines", reason: ReasonOnlyEvent, sources: 2},
		{name: "a clear winner among several", events: []calendar.Event{ev("On time", 0, 30, teams), ev("Started 40 min ago", -40, 20, teams)},
			from: 0, to: 25, app: "Teams", want: "On time", reason: "highest score, 40 ahead of the next"},
		{name: "several, none clearing the threshold", events: []calendar.Event{ev("On time", 0, 60, nil), ev("Started 40 min ago", -40, 60, nil)},
			from: 0, to: 10},
		// Item 10: entries nobody joins neither match nor get in the way.
		{name: "a pool schedule doesn't stand in a meeting's way", events: []calendar.Event{
			ev("Lane swim", -3*60, 25, func(e *calendar.Event) { e.ParticipantCount = 0 }),
			ev("Weekly sync", 0, 30, func(e *calendar.Event) { e.Platform = "Teams"; e.ParticipantCount = 12 })},
			from: 5, to: 28, want: "Weekly sync", reason: ReasonOnlyEvent},
		{name: "a pool schedule alone never matches", events: []calendar.Event{ev("Lane swim", -3*60, 25, func(e *calendar.Event) { e.ParticipantCount = 0 })},
			from: 5, to: 28},
		{name: "no end yet: the start rule, still meeting-like only", events: []calendar.Event{
			ev("Lane swim", -3*60, 25, func(e *calendar.Event) { e.ParticipantCount = 0 }),
			ev("Weekly sync", 0, 30, func(e *calendar.Event) { e.Platform = "Teams"; e.ParticipantCount = 12 })},
			from: 5, noEnd: true, want: "Weekly sync", reason: ReasonOnlyEvent},
		// Item 11: the meeting window's title tells two 09:00 meetings apart.
		{name: "the window title picks between two meetings", events: []calendar.Event{ev("RAG Sync", 0, 30, teams), ev("Budget review", 0, 30, teams)},
			from: 1, to: 28, app: "Teams", window: "RAG Sync | Microsoft Teams", want: "RAG Sync", reason: ReasonWindowTitle},
		{name: "a generic window title adds nothing", events: []calendar.Event{ev("RAG Sync", 0, 30, teams), ev("Budget review", 0, 30, teams)},
			from: 1, to: 28, app: "Teams", window: "Meeting | Microsoft Teams"},
		{name: "a strong title match on a short overlap", events: []calendar.Event{ev("RAG Sync", 0, 30, teams), ev("Budget review", 20, 80, teams)},
			from: 25, to: 70, app: "Teams", window: "RAG Sync | Microsoft Teams - Google Chrome", want: "RAG Sync", reason: ReasonWindowTitle},
		{name: "the title picks between two it names", events: []calendar.Event{ev("RAG Sync", 0, 30, teams), ev("RAG Sync prep notes", 0, 30, teams)},
			from: 1, to: 28, app: "Teams", window: "RAG Sync | Microsoft Teams", want: "RAG Sync"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			providers := []Provider{&fakeProvider{name: "work", events: tt.events}}
			if tt.sources == 2 {
				providers = []Provider{&fakeProvider{name: "work", events: tt.events[:1]}, &fakeProvider{name: "ics", events: tt.events[1:]}}
			}
			en, err := NewDefaultEnricher(defaultCalendarCfg(), providers)
			if err != nil {
				t.Fatal(err)
			}
			in := calendar.MatchInput{SessionID: "s", StartTime: at(tt.from), MeetingURL: tt.url, Platform: tt.app, WindowTitle: tt.window}
			if !tt.noEnd {
				in.EndTime = at(tt.to)
			}
			got, err := en.Enrich(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tt.want == "" && got != nil:
				t.Errorf("matched %q (%s, score %d)", got.Title, got.MatchReason, got.MatchScore)
			case tt.want != "" && (got == nil || got.Title != tt.want):
				t.Errorf("match = %+v, want %q", got, tt.want)
			case got != nil && tt.reason != "" && got.MatchReason != tt.reason:
				t.Errorf("reason = %q, want %q", got.MatchReason, tt.reason)
			}
		})
	}
}

// TestEnrichRealDay replays a real working day (Wed 2026-11-25, times and
// attendee counts only; the titles are made up): Teams meetings, a Meet
// one, and a subscribed pool schedule that overlaps everything. Hotkey
// recordings carry no platform.
func TestEnrichRealDay(t *testing.T) {
	day := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	at := func(hh, mm int) time.Time {
		return day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute)
	}
	meeting := func(title string, h1, m1, h2, m2, people int, platform, response string) calendar.Event {
		return calendar.Event{EventID: title, Title: title, StartTime: at(h1, m1), EndTime: at(h2, m2), Platform: platform,
			MeetingURL: "https://example.com/join/" + strings.ReplaceAll(title, " ", "-"), ParticipantCount: people, MyResponse: response}
	}
	pool := func(h1, m1, h2, m2 int) calendar.Event {
		return calendar.Event{Title: "Pool schedule", StartTime: at(h1, m1), EndTime: at(h2, m2)}
	}
	events := []calendar.Event{
		meeting("Early sync", 4, 0, 4, 30, 14, "Teams", ""),
		meeting("All hands prep", 4, 30, 5, 0, 27, "Teams", ""),
		meeting("Platform review", 9, 0, 10, 0, 12, "Teams", calendar.ResponseTentative),
		meeting("Design huddle", 9, 30, 10, 0, 9, "Teams", calendar.ResponseAccepted),
		meeting("Town hall", 11, 0, 11, 30, 69, "Teams", ""),
		meeting("Roadmap", 11, 30, 12, 0, 7, "Teams", ""),
		meeting("One on one", 13, 30, 14, 0, 2, "Teams", calendar.ResponseAccepted),
		meeting("Partner call", 16, 30, 17, 0, 8, "Meet", ""),
		pool(6, 0, 7, 0), pool(7, 0, 9, 45), pool(9, 45, 14, 25), pool(14, 25, 18, 30), pool(18, 30, 20, 30),
	}
	en, err := NewDefaultEnricher(defaultCalendarCfg(), []Provider{&fakeProvider{name: "work", events: events}})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []struct {
		h1, m1, h2, m2 int
		want           string
	}{
		{9, 33, 10, 44, "Design huddle"},
		{13, 16, 13, 35, ""},
		{13, 36, 14, 2, "One on one"},
		{18, 0, 18, 29, ""},
	} {
		got, err := en.Enrich(context.Background(), calendar.MatchInput{SessionID: "s", StartTime: at(rec.h1, rec.m1), EndTime: at(rec.h2, rec.m2), Platform: "Unknown"})
		if err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("%02d:%02d-%02d:%02d", rec.h1, rec.m1, rec.h2, rec.m2)
		switch {
		case rec.want == "" && got != nil:
			t.Errorf("%s matched %q (%s)", name, got.Title, got.MatchReason)
		case rec.want != "" && (got == nil || got.Title != rec.want):
			t.Errorf("%s: match = %+v, want %q", name, got, rec.want)
		}
	}
}

func TestTitleLikeness(t *testing.T) {
	for _, tt := range []struct {
		window, event string
		want          int
	}{
		{"RAG Sync | Microsoft Teams", "RAG Sync", 30},
		{"RAG Sync | Microsoft Teams", "rag-sync 🚀", 30},
		{"RAG Sync | Microsoft Teams", "Weekly RAG sync with Ada", 20},
		{"RAG Sync | Microsoft Teams", "Budget review", 0},
		{"Meeting | Microsoft Teams", "Team meeting", 0},
		{"Microsoft Teams", "RAG Sync", 0},
		{"", "RAG Sync", 0},
	} {
		if got := scoreTitle(calendar.Event{Title: tt.event}, tt.window); got != tt.want {
			t.Errorf("scoreTitle(%q, %q) = %d, want %d", tt.window, tt.event, got, tt.want)
		}
	}
}

// TestPoolScheduleDoesntBlockAMeeting: a hotkey recording at 09:05, a
// 06:00–09:25 entry nobody joins (no attendees, no location) and a
// 09:00–09:30 Teams meeting with 12 people: the meeting, whether or not
// the recording's end is known.
func TestPoolScheduleDoesntBlockAMeeting(t *testing.T) {
	day := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	at := func(hh, mm int) time.Time {
		return day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute)
	}
	events := []calendar.Event{
		{Title: "Pool schedule", StartTime: at(6, 0), EndTime: at(9, 25)},
		{EventID: "m", Title: "Weekly sync", StartTime: at(9, 0), EndTime: at(9, 30), Platform: "Teams", ParticipantCount: 12},
	}
	en, err := NewDefaultEnricher(defaultCalendarCfg(), []Provider{&fakeProvider{name: "work", events: events}})
	if err != nil {
		t.Fatal(err)
	}
	for _, end := range []time.Time{at(9, 28), {}} {
		got, err := en.Enrich(context.Background(), calendar.MatchInput{SessionID: "s", StartTime: at(9, 5), EndTime: end})
		if err != nil || got == nil || got.Title != "Weekly sync" || got.MatchReason != ReasonOnlyEvent {
			t.Errorf("end %v: match = %+v, %v", end, got, err)
		}
	}
}
