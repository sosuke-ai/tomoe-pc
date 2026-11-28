package publish

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/publish"
)

// A synthetic meeting: every name and line here is made up.
func syntheticSession() *session.Session {
	start := time.Date(2026, 11, 13, 9, 30, 0, 0, time.UTC)
	return &session.Session{
		ID:        "0b9f6c1e-0000-4000-8000-000000000001",
		Title:     "Teams Meeting 2026-11-13 09:30",
		Platform:  "Teams",
		Language:  "en",
		CreatedAt: start,
		EndedAt:   start.Add(90 * time.Second),
		Duration:  90,
		Segments: []session.Segment{
			{ID: "3", Speaker: "Person 2", Text: "  Friday works.  ", StartTime: 7.0004, EndTime: 9.25, Source: "monitor"},
			{ID: "1", Speaker: "You", Text: "Shall we start?", StartTime: 0.5, EndTime: 1.7496, Source: "mic"},
			{ID: "2", Speaker: "Kai Moreno", Text: "   ", StartTime: 2, EndTime: 3, Source: "monitor"},
			{ID: "4", Speaker: "Kai Moreno", Text: "gone", StartTime: 4, EndTime: 5, Source: "monitor", Status: session.StatusRemoved},
			{ID: "5", Speaker: "Kai Moreno", Text: "Ami ekmot.", StartTime: 10, EndTime: 9.5, Source: "monitor", Language: "bn"},
			{ID: "6", Speaker: "You", Text: "Great.", StartTime: 12, EndTime: 13, Source: "mic", Language: "en"},
		},
	}
}

func TestFromSession(t *testing.T) {
	sess := syntheticSession()
	got := FromSession(nil, nil, "", sess, "")
	if !strings.HasPrefix(got.Formats.VTT, "WEBVTT\n\nNOTE\nTitle: Teams Meeting 2026-11-13 09:30\n") ||
		!strings.Contains(got.Formats.VTT, "00:00:00.500 --> 00:00:01.750\n<v You>Shall we start?</v>\n") {
		t.Errorf("formats.vtt =\n%s", got.Formats.VTT)
	}
	got.Formats = publish.Formats{}
	want := publish.Transcript{
		SessionID:       sess.ID,
		Title:           "Teams Meeting 2026-11-13 09:30",
		StartedAt:       sess.CreatedAt,
		EndedAt:         sess.EndedAt,
		DurationSeconds: 90,
		Platform:        "Teams",
		Language:        "en",
		Segments: []publish.Segment{
			{StartMS: 500, EndMS: 1750, Speaker: "You", You: true, Text: "Shall we start?"},
			{StartMS: 7000, EndMS: 9250, Speaker: "Person 2", Text: "Friday works."},
			{StartMS: 10000, EndMS: 10000, Speaker: "Kai Moreno", Text: "Ami ekmot.", Language: "bn"},
			{StartMS: 12000, EndMS: 13000, Speaker: "You", You: true, Text: "Great."},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FromSession:\n got %+v\nwant %+v", got, want)
	}
	if sess.Segments[0].ID != "3" {
		t.Error("FromSession reordered the session's own segments")
	}
}

func TestFromSessionEmpty(t *testing.T) {
	sess := &session.Session{ID: "s-empty", CreatedAt: time.Date(2026, 11, 13, 9, 30, 0, 0, time.UTC)}
	got := FromSession(nil, nil, "", sess, "")
	if got.Segments == nil || len(got.Segments) != 0 {
		t.Errorf("segments = %#v, want an empty list (never null on the wire)", got.Segments)
	}
	if got.Title != "Session 2026-11-13 09:30" {
		t.Errorf("an untitled session's title = %q", got.Title)
	}
}

func TestFromSessionCompanionFiles(t *testing.T) {
	base := t.TempDir()
	store := session.NewStore(base)
	sess := syntheticSession()
	dir := filepath.Join(base, sess.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("calendar.json", `{"writer":"musubi","subject":"Planning  sync","organizer":{"name":"Robin Vale","email":"robin@example.com"},"invitees":[{"name":"Kai Moreno"},{"name":"robin vale"}]}`)
	write("teams.json", `{"writer":"musubi","source":"teams","subject":"Planning (Teams)","start":"2026-11-13T09:30:00Z","turns":[{"speaker":"Kai Moreno","offset":1,"text":"hi"}]}`)

	got := FromSession(store, nil, dir, sess, "")
	if got.Title != "Planning sync" || got.CalendarTitle != "Planning sync" {
		t.Errorf("title %q, calendar title %q: want the calendar's subject", got.Title, got.CalendarTitle)
	}
	if got.TeamsTitle != "Planning (Teams)" {
		t.Errorf("teams title = %q", got.TeamsTitle)
	}
	if want := []publish.Person{{Name: "Robin Vale"}, {Name: "Kai Moreno"}}; !reflect.DeepEqual(got.Attendees, want) {
		t.Errorf("attendees = %+v, want %+v", got.Attendees, want)
	}

	// A title the user gave wins over the calendar's.
	sess.Title, sess.TitleSet = "Our planning", true
	if got := FromSession(store, nil, dir, sess, ""); got.Title != "Our planning" || got.CalendarTitle != "Planning sync" {
		t.Errorf("with the user's title: title %q, calendar title %q", got.Title, got.CalendarTitle)
	}
}

func TestFromSessionTomoeCalendarMatch(t *testing.T) {
	base := t.TempDir()
	store := session.NewStore(base)
	sess := syntheticSession()
	dir := filepath.Join(base, sess.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "calendar.json"), []byte(`{"writer":"musubi","subject":"Planning sync","invitees":[{"name":"Kai Moreno"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	matches := icalendar.NewStore(t.TempDir())
	if err := matches.Save(&icalendar.CachedMatch{SessionID: sess.ID, CalendarEvent: &calendar.Event{
		Title:        "Analytical  engines",
		Organizer:    &calendar.Participant{Name: "Ada Lovelace", Email: "ada@example.com"},
		Participants: []calendar.Participant{{Name: "Ada Lovelace"}, {Email: "alan@example.com"}, {Name: " "}},
	}}); err != nil {
		t.Fatal(err)
	}

	// Tomoe's own match comes before the companion app's calendar.json.
	got := FromSession(store, matches, dir, sess, "")
	if got.Title != "Analytical engines" || got.CalendarTitle != "Analytical engines" {
		t.Errorf("title %q, calendar title %q: want Tomoe's match", got.Title, got.CalendarTitle)
	}
	if want := []publish.Person{{Name: "Ada Lovelace"}, {Name: "alan@example.com"}}; !reflect.DeepEqual(got.Attendees, want) {
		t.Errorf("attendees = %+v, want %+v", got.Attendees, want)
	}

	// Without one, calendar.json still names it.
	if got := FromSession(store, icalendar.NewStore(t.TempDir()), dir, sess, ""); got.Title != "Planning sync" || len(got.Attendees) != 1 {
		t.Errorf("without Tomoe's match: title %q, attendees %+v", got.Title, got.Attendees)
	}
}

func TestFromSessionYourName(t *testing.T) {
	got := FromSession(nil, nil, "", syntheticSession(), "Robin Vale")
	if got.Segments[0].Speaker != "Robin Vale" || !got.Segments[0].You || got.Segments[1].Speaker != "Person 2" {
		t.Errorf("segments = %+v", got.Segments)
	}
	if !strings.Contains(got.Formats.VTT, "<v Robin Vale>Shall we start?</v>") {
		t.Errorf("formats.vtt doesn't name the user:\n%s", got.Formats.VTT)
	}
	// The VTT carries the title publishers get (the calendar's, say), not session.json's.
	if !strings.Contains(got.Formats.VTT, "Title: "+got.Title+"\n") {
		t.Errorf("formats.vtt title:\n%s", got.Formats.VTT)
	}
}
