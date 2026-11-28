package ical

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
)

func openFixture(t *testing.T, name string) io.ReadCloser {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatalf("open fixture %s: %v", name, err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestParseICSExtractsSummaryAndTimes(t *testing.T) {
	f := openFixture(t, "personal.ics")

	from := time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC)
	to := from.Add(6 * time.Hour)

	events, err := parseICS("Personal", f, from, to)
	if err != nil {
		t.Fatalf("parseICS: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events in window, want 2", len(events))
	}
	if events[0].Title != "Q3 review with Aniel" {
		t.Errorf("events[0].Title = %q", events[0].Title)
	}
	if events[0].MeetingURL != "https://meet.google.com/abc-defg-hij" {
		t.Errorf("events[0].MeetingURL = %q", events[0].MeetingURL)
	}
	if events[1].Title != "Design review" {
		t.Errorf("events[1].Title = %q", events[1].Title)
	}
	if events[1].MeetingURL == "" {
		t.Errorf("events[1] should have a Zoom URL, got empty")
	}
}

func TestParseICSExtractsAttendees(t *testing.T) {
	f := openFixture(t, "personal.ics")
	from := time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC)
	to := from.Add(6 * time.Hour)

	events, err := parseICS("Personal", f, from, to)
	if err != nil {
		t.Fatal(err)
	}
	first := events[0]
	if first.Organizer == nil || first.Organizer.Email != "aniel@example.com" || first.Organizer.Name != "Aniel Sharma" {
		t.Errorf("organizer: %+v", first.Organizer)
	}
	if !first.Organizer.IsOrganizer {
		t.Error("organizer.IsOrganizer should be true")
	}
	if len(first.Participants) != 2 {
		t.Errorf("participants count = %d, want 2", len(first.Participants))
	}
	if first.ParticipantCount != 2 {
		t.Errorf("ParticipantCount = %d, want 2", first.ParticipantCount)
	}
	// Chair role should also flag IsOrganizer on the matching attendee.
	var seenChair bool
	for _, p := range first.Participants {
		if p.Email == "aniel@example.com" {
			if !p.IsOrganizer {
				t.Errorf("attendee with ROLE=CHAIR should be IsOrganizer; got %+v", p)
			}
			seenChair = true
		}
	}
	if !seenChair {
		t.Error("did not find the CHAIR attendee")
	}
}

func TestParseICSNormalizesStatus(t *testing.T) {
	f := openFixture(t, "personal.ics")
	from := time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC)
	to := from.Add(6 * time.Hour)

	events, _ := parseICS("Personal", f, from, to)
	second := events[1] // "Design review"
	statuses := map[string]string{}
	for _, p := range second.Participants {
		statuses[p.Email] = p.ResponseStatus
	}
	if statuses["priya@example.com"] != "accepted" {
		t.Errorf("priya = %q", statuses["priya@example.com"])
	}
	if statuses["imran@sosuke.ai"] != "tentative" {
		t.Errorf("imran = %q", statuses["imran@sosuke.ai"])
	}
	if statuses["aniel@example.com"] != "declined" {
		t.Errorf("aniel = %q", statuses["aniel@example.com"])
	}
}

func TestParseICSPrivacyStripped(t *testing.T) {
	f := openFixture(t, "privacy-stripped.ics")
	from := time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC)
	to := from.Add(6 * time.Hour)

	events, err := parseICS("Personal", f, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	e := events[0]
	if e.Title != "Confidential 1:1" {
		t.Errorf("title = %q", e.Title)
	}
	if len(e.Participants) != 0 {
		t.Errorf("participants should be empty for a privacy-stripped feed; got %+v", e.Participants)
	}
	if e.ParticipantCount != 0 {
		t.Errorf("ParticipantCount = %d, want 0", e.ParticipantCount)
	}
}

func TestParseICSFiltersByWindow(t *testing.T) {
	f := openFixture(t, "personal.ics")
	// Window only covers the morning event.
	from := time.Date(2026, 9, 20, 9, 30, 0, 0, time.UTC)
	to := time.Date(2026, 9, 20, 11, 0, 0, 0, time.UTC)

	events, err := parseICS("Personal", f, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Title != "Q3 review with Aniel" {
		t.Errorf("got %d events; first title = %q; want just the Q3 review", len(events), func() string {
			if len(events) == 0 {
				return ""
			}
			return events[0].Title
		}())
	}
}

func TestParseICSMalformedReturnsError(t *testing.T) {
	_, err := parseICS("bad", strings.NewReader("not an ical"), time.Time{}, time.Time{}.Add(time.Hour))
	if err == nil {
		t.Error("expected error on malformed input")
	}
}

func TestNewRejectsEmptyArgs(t *testing.T) {
	if _, err := New("", "https://a", nil); err == nil {
		t.Error("empty name should be rejected")
	}
	if _, err := New("N", "", nil); err == nil {
		t.Error("empty URL should be rejected")
	}
	if _, err := New("N", "https://a", nil); err != nil {
		t.Errorf("valid args should not error: %v", err)
	}
}

func TestProviderListEventsOverHTTP(t *testing.T) {
	data, err := os.ReadFile("testdata/personal.ics")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/calendar")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	p, err := New("Personal", srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC)
	events, err := p.ListEvents(t.Context(), from, from.Add(6*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Errorf("got %d events, want 2", len(events))
	}
}

func TestProviderListEventsNon200Errors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	p, err := New("Personal", srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.ListEvents(t.Context(), time.Time{}, time.Now())
	if err == nil {
		t.Fatal("expected error for 401")
	}
}

func TestParseICSStatusAndAllDay(t *testing.T) {
	const doc = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\n" +
		"BEGIN:VEVENT\r\nUID:a@example.com\r\nDTSTART:20261128T150000Z\r\nDTEND:20261128T153000Z\r\nSUMMARY:Engine review\r\nSTATUS:CANCELLED\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:b@example.com\r\nDTSTART;VALUE=DATE:20261128\r\nDTEND;VALUE=DATE:20261129\r\nSUMMARY:Out of office\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:c@example.com\r\nDTSTART:20261128T160000Z\r\nDTEND:20261128T163000Z\r\nSUMMARY:Sync\r\nSTATUS:CONFIRMED\r\nEND:VEVENT\r\n" +
		"END:VCALENDAR\r\n"
	from := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	events, err := parseICS("test", strings.NewReader(doc), from, from.Add(72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]calendar.Event{}
	for _, e := range events {
		got[e.Title] = e
	}
	if e := got["Engine review"]; e.Status != calendar.StatusCancelled || e.Matchable() {
		t.Errorf("cancelled event = %+v", e)
	}
	if e := got["Out of office"]; !e.AllDay || e.Matchable() {
		t.Errorf("all-day event = %+v", e)
	}
	if e := got["Sync"]; e.Status != calendar.StatusConfirmed || e.AllDay || !e.Matchable() {
		t.Errorf("confirmed event = %+v", e)
	}
}

func TestProviderMyResponseFromMyEmails(t *testing.T) {
	const doc = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\n" +
		"BEGIN:VEVENT\r\nUID:a@example.com\r\nDTSTART:20261128T150000Z\r\nDTEND:20261128T153000Z\r\nSUMMARY:Engine review\r\n" +
		"ORGANIZER;CN=Ada Lovelace:mailto:ada@example.com\r\n" +
		"ATTENDEE;CN=Ada Lovelace;PARTSTAT=ACCEPTED:mailto:ada@example.com\r\n" +
		"ATTENDEE;CN=Alan Turing;PARTSTAT=DECLINED:mailto:Alan@Example.com\r\nEND:VEVENT\r\n" +
		"END:VCALENDAR\r\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(doc)) }))
	defer srv.Close()
	p, err := New("Personal", srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	events, err := p.ListEvents(t.Context(), from, from.Add(24*time.Hour))
	if err != nil || len(events) != 1 || events[0].MyResponse != "" {
		t.Fatalf("without my_emails: %+v, %v", events, err)
	}
	p.SetMyEmails([]string{" alan@example.com "})
	events, _ = p.ListEvents(t.Context(), from, from.Add(24*time.Hour))
	if events[0].MyResponse != calendar.ResponseDeclined {
		t.Errorf("MyResponse = %q, want declined", events[0].MyResponse)
	}
}

// TestErrorsDontShowTheURL: an ICS URL is a secret, and errors go to the log.
func TestErrorsDontShowTheURL(t *testing.T) {
	p, err := New("Personal", "http://127.0.0.1:1/s3cret-token.ics", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.ListEvents(t.Context(), time.Now(), time.Now().Add(time.Hour))
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("err = %v", err)
	}
	p, _ = New("Personal", "http://[::1]:namedport/s3cret-token.ics", nil)
	if _, err = p.ListEvents(t.Context(), time.Now(), time.Now().Add(time.Hour)); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("err = %v", err)
	}
}
