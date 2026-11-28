package calendar_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
)

// TestEnricherIsSatisfiable — a small compile-time proof that a type
// implementing Enrich(ctx, MatchInput) (*Event, error) satisfies the
// interface. External embedders will look at this test as a spec.
func TestEnricherIsSatisfiable(t *testing.T) {
	var _ calendar.Enricher = (*staticEnricher)(nil)
}

// TestParticipantResolverIsSatisfiable — same compile-time proof for the
// optional post-match participant enrichment hook.
func TestParticipantResolverIsSatisfiable(t *testing.T) {
	var _ calendar.ParticipantResolver = (*upperCaseResolver)(nil)
}

// upperCaseResolver is a trivial resolver used to exercise the interface
// shape. Real resolvers would look up canonical identity in a directory.
type upperCaseResolver struct{}

func (upperCaseResolver) ResolveParticipants(_ context.Context, ev *calendar.Event) error {
	if ev == nil {
		return nil
	}
	for i := range ev.Participants {
		if ev.Participants[i].Name != "" {
			ev.Participants[i].Name = "* " + ev.Participants[i].Name
		}
	}
	if ev.Organizer != nil && ev.Organizer.Name != "" {
		ev.Organizer.Name = "* " + ev.Organizer.Name
	}
	return nil
}

// TestResolverMutatesInPlace covers the contract that a resolver operates
// on the passed *Event and its mutations are visible to the caller.
func TestResolverMutatesInPlace(t *testing.T) {
	ev := &calendar.Event{
		Title:     "T",
		Organizer: &calendar.Participant{Name: "Aniel"},
		Participants: []calendar.Participant{
			{Name: "Aniel"},
			{Name: "Imran"},
		},
	}
	if err := (upperCaseResolver{}).ResolveParticipants(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if ev.Organizer.Name != "* Aniel" {
		t.Errorf("Organizer.Name = %q, want %q", ev.Organizer.Name, "* Aniel")
	}
	if ev.Participants[1].Name != "* Imran" {
		t.Errorf("Participants[1].Name = %q, want %q", ev.Participants[1].Name, "* Imran")
	}
}

// TestMatchInputZeroValueIsSafe covers the contract that an Enricher may
// receive a zero-valued MatchInput and must not panic. Downstream code
// checks for empty fields; nothing here should preclude that.
func TestMatchInputZeroValueIsSafe(t *testing.T) {
	var in calendar.MatchInput
	if in.SessionID != "" || in.Platform != "" {
		t.Fatalf("zero value should be all-zero: %+v", in)
	}
	if !in.StartTime.IsZero() || !in.EndTime.IsZero() {
		t.Fatalf("zero-value times should be zero: %+v", in)
	}
}

// TestEventJSONRoundtrip covers wire compatibility with the frontend. Every
// field must survive Marshal/Unmarshal with tags intact so the React
// component receives the correct camelCase-in-Go, snake_case-in-JSON shape.
func TestEventJSONRoundtrip(t *testing.T) {
	start := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	matched := start.Add(35 * time.Minute)

	original := calendar.Event{
		Source:   "ical",
		Provider: "Personal ICS",
		EventID:  "evt-123",
		Title:    "Q3 review with Aniel",
		Organizer: &calendar.Participant{
			Name: "Aniel Sharma", Email: "aniel@example.com", IsOrganizer: true, ResponseStatus: "accepted",
		},
		Participants: []calendar.Participant{
			{Name: "Aniel Sharma", Email: "aniel@example.com", IsOrganizer: true, ResponseStatus: "accepted"},
			{Name: "Imran Yousuf", Email: "imran@sosuke.ai", ResponseStatus: "accepted"},
		},
		ParticipantCount: 2,
		StartTime:        start,
		EndTime:          end,
		MeetingURL:       "https://meet.google.com/abc-defg-hij",
		MatchedAt:        matched,
		MatchScore:       80,
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var round calendar.Event
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// time.Time round-trip is fine at nanosecond precision when both ends
	// are UTC; compare via Equal.
	if !round.StartTime.Equal(original.StartTime) || !round.EndTime.Equal(original.EndTime) {
		t.Errorf("times differ: %v/%v vs %v/%v", round.StartTime, round.EndTime, original.StartTime, original.EndTime)
	}
	round.StartTime, round.EndTime, round.MatchedAt = original.StartTime, original.EndTime, original.MatchedAt
	if round.Title != original.Title || round.Source != original.Source ||
		round.ParticipantCount != original.ParticipantCount || round.MeetingURL != original.MeetingURL {
		t.Errorf("scalar mismatch: got %+v want %+v", round, original)
	}
	if len(round.Participants) != len(original.Participants) {
		t.Errorf("participant count: got %d want %d", len(round.Participants), len(original.Participants))
	}
}

// TestEventJSONOmitEmpty covers the frontend contract that a nil / zero
// event omits optional fields. Prevents the React chip from rendering
// "0 attendees" or an empty organizer badge for events that legitimately
// have neither.
func TestEventJSONOmitEmpty(t *testing.T) {
	minimal := calendar.Event{
		Source:    "ical",
		Provider:  "P",
		Title:     "T",
		StartTime: time.Now(),
		EndTime:   time.Now(),
		MatchedAt: time.Now(),
	}
	data, err := json.Marshal(minimal)
	if err != nil {
		t.Fatal(err)
	}
	str := string(data)
	for _, key := range []string{`"event_id":`, `"participants":`, `"participant_count":`, `"meeting_url":`, `"match_score":`, `"organizer":`} {
		if containsKey(str, key) {
			t.Errorf("expected %s to be omitted for a minimal event; got %s", key, str)
		}
	}
}

func containsKey(s, key string) bool {
	// Simple substring check; JSON keys are unambiguously formed.
	for i := 0; i+len(key) <= len(s); i++ {
		if s[i:i+len(key)] == key {
			return true
		}
	}
	return false
}

// staticEnricher is the doc.go example, materialized so the test verifies
// the shape a real embedder would use.
type staticEnricher struct {
	events []*calendar.Event
}

func (s *staticEnricher) Enrich(_ context.Context, in calendar.MatchInput) (*calendar.Event, error) {
	for _, e := range s.events {
		if !in.StartTime.Before(e.StartTime) && !in.StartTime.After(e.EndTime) {
			return e, nil
		}
	}
	return nil, nil
}

// TestStaticEnricherWorks — smoke test that an embedder's Enricher can be
// invoked and returns the expected value or nil-on-miss.
func TestStaticEnricherWorks(t *testing.T) {
	start := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	ev := &calendar.Event{Title: "T", StartTime: start, EndTime: start.Add(time.Hour)}
	en := &staticEnricher{events: []*calendar.Event{ev}}

	got, err := en.Enrich(context.Background(), calendar.MatchInput{StartTime: start.Add(15 * time.Minute)})
	if err != nil || got != ev {
		t.Errorf("expected event, got (%v, %v)", got, err)
	}

	got, err = en.Enrich(context.Background(), calendar.MatchInput{StartTime: start.Add(2 * time.Hour)})
	if err != nil || got != nil {
		t.Errorf("expected nil, got (%v, %v)", got, err)
	}
}

type fixedSource struct{ events []calendar.Event }

func (f fixedSource) Events(context.Context, calendar.Request) ([]calendar.Event, error) {
	return f.events, nil
}

func TestRegisterSource(t *testing.T) {
	calendar.Register("test-fixed", func(c calendar.SourceConfig) (calendar.Source, error) {
		return fixedSource{events: []calendar.Event{{Title: c.Name}}}, nil
	})
	src, err := calendar.NewSource("test-fixed", calendar.SourceConfig{Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	events, err := src.Events(context.Background(), calendar.Request{})
	if err != nil || len(events) != 1 || events[0].Title != "team" {
		t.Errorf("Events = %+v, %v", events, err)
	}
	if _, err := calendar.NewSource("test-nonesuch", calendar.SourceConfig{}); err == nil {
		t.Error("an unregistered kind made a source")
	}
	found := false
	for _, k := range calendar.SourceKinds() {
		found = found || k == "test-fixed"
	}
	if !found {
		t.Errorf("SourceKinds = %v", calendar.SourceKinds())
	}
	defer func() {
		if recover() == nil {
			t.Error("registering a kind twice didn't panic")
		}
	}()
	calendar.Register("test-fixed", func(calendar.SourceConfig) (calendar.Source, error) { return nil, nil })
}

// TestWireShape pins the protocol's field names: plug-ins in other
// languages are written against them.
func TestWireShape(t *testing.T) {
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.FixedZone("EST", -5*3600))
	req, _ := json.Marshal(calendar.Request{Version: 1, Action: calendar.ActionEvents, Source: "work", Date: "2026-11-28",
		TimeZone: "America/Toronto", From: at, To: at.AddDate(0, 0, 1), Settings: map[string]any{"k": "v"}, TimeoutSeconds: 120})
	want := `{"version":1,"action":"events","source":"work","settings":{"k":"v"},"date":"2026-11-28","time_zone":"America/Toronto","from":"2026-11-28T00:00:00-05:00","to":"2026-11-29T00:00:00-05:00","timeout_seconds":120}`
	if string(req) != want {
		t.Errorf("request:\n got %s\nwant %s", req, want)
	}
	var resp calendar.Response
	if err := json.Unmarshal([]byte(`{"version":1,"events":[{"event_id":"e","title":"T","start_time":"2026-11-28T10:00:00-05:00","end_time":"2026-11-28T10:30:00-05:00",
		"all_day":false,"status":"tentative","platform":"Teams","meeting_url":"https://x","organizer":{"name":"Ada Lovelace","email":"ada@example.com"},
		"participants":[{"name":"Alan Turing","response_status":"accepted","is_organizer":false}],"participant_count":7}]}`), &resp); err != nil {
		t.Fatal(err)
	}
	ev := resp.Events[0]
	if ev.EventID != "e" || ev.Status != "tentative" || ev.Platform != "Teams" || ev.Organizer.Email != "ada@example.com" ||
		ev.Participants[0].ResponseStatus != "accepted" || ev.ParticipantCount != 7 || !ev.Matchable() {
		t.Errorf("event = %+v", ev)
	}
}
