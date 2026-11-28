package calendar

import (
	"context"
	"errors"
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

// Recordings started by hand carry only their start time: the rules for
// matching on time alone.
func TestEnrichOnTimeAlone(t *testing.T) {
	base := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	ev := func(title string, start time.Time, minutes int, extra func(*calendar.Event)) calendar.Event {
		e := calendar.Event{EventID: title, Title: title, StartTime: start, EndTime: start.Add(time.Duration(minutes) * time.Minute)}
		if extra != nil {
			extra(&e)
		}
		return e
	}
	teams := func(e *calendar.Event) { e.Platform = "Teams" }
	tests := []struct {
		name    string
		events  []calendar.Event
		start   time.Time
		url     string
		app     string // the meeting app Tomoe detected
		want    string // "" for no match
		reason  string
		sources int // providers the events are split over (1 or 2)
	}{
		{name: "hotkey recording 4 min late into a lone event", events: []calendar.Event{ev("Analytical engines", base, 30, nil)},
			start: base.Add(4 * time.Minute), want: "Analytical engines", reason: ReasonOnlyEvent},
		{name: "started 12 min into a 30-min event", events: []calendar.Event{ev("Analytical engines", base, 30, nil)},
			start: base.Add(12 * time.Minute), want: "Analytical engines", reason: ReasonOnlyEvent},
		{name: "started 40 min into a 2-hour workshop", events: []calendar.Event{ev("Workshop", base, 120, nil)},
			start: base.Add(40 * time.Minute), want: "Workshop", reason: ReasonOnlyEvent},
		{name: "after the event ended", events: []calendar.Event{ev("Analytical engines", base, 30, nil)},
			start: base.Add(31 * time.Minute)},
		{name: "two overlapping events", events: []calendar.Event{ev("Engines", base, 30, nil), ev("Looms", base.Add(5*time.Minute), 30, nil)},
			start: base.Add(6 * time.Minute)},
		{name: "a declined lone event", events: []calendar.Event{ev("Engines", base, 30, func(e *calendar.Event) { e.MyResponse = calendar.ResponseDeclined })},
			start: base.Add(time.Minute)},
		{name: "a declined event matches on its join URL", events: []calendar.Event{ev("Engines", base, 30, func(e *calendar.Event) {
			e.MyResponse = calendar.ResponseDeclined
			e.MeetingURL = "https://meet.google.com/abc-defg-hij"
		})}, start: base.Add(time.Minute), url: "https://meet.google.com/abc-defg-hij", want: "Engines", reason: ReasonOnlyEvent},
		{name: "a declined event beside a lone plausible one", events: []calendar.Event{
			ev("Declined", base, 30, func(e *calendar.Event) { e.MyResponse = calendar.ResponseDeclined }), ev("Accepted", base, 30, nil)},
			start: base.Add(time.Minute), want: "Accepted", reason: ReasonOnlyEvent},
		{name: "cancelled and all-day events don't count", events: []calendar.Event{
			ev("Cancelled", base, 30, func(e *calendar.Event) { e.Status = calendar.StatusCancelled }),
			ev("Out of office", base.Add(-15*time.Hour), 24*60, func(e *calendar.Event) { e.AllDay = true }),
			ev("Engines", base, 30, nil)},
			start: base.Add(time.Minute), want: "Engines", reason: ReasonOnlyEvent},
		{name: "the same event from two sources is one event", events: []calendar.Event{ev("Engines", base, 30, nil), ev("Engines", base, 30, func(e *calendar.Event) { e.EventID = "other-id" })},
			start: base.Add(time.Minute), want: "Engines", reason: ReasonOnlyEvent, sources: 2},
		{name: "a clear winner among several", events: []calendar.Event{
			ev("On time", base, 30, teams), ev("Started 40 min ago", base.Add(-40*time.Minute), 60, teams)},
			start: base, app: "Teams", want: "On time", reason: "highest score, 30 ahead of the next"},
		{name: "several, none clearing the threshold", events: []calendar.Event{
			ev("On time", base, 30, nil), ev("Started 40 min ago", base.Add(-40*time.Minute), 60, nil)},
			start: base},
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
			got, err := en.Enrich(context.Background(), calendar.MatchInput{SessionID: "s", StartTime: tt.start, MeetingURL: tt.url, Platform: tt.app})
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tt.want == "" && got != nil:
				t.Errorf("matched %q (%s)", got.Title, got.MatchReason)
			case tt.want != "" && (got == nil || got.Title != tt.want):
				t.Errorf("match = %+v, want %q", got, tt.want)
			case got != nil && got.MatchReason != tt.reason:
				t.Errorf("reason = %q, want %q", got.MatchReason, tt.reason)
			}
		})
	}
}
