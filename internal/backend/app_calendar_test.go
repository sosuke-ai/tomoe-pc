package backend

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// mockEnricher returns a canned event and counts its calls: exactly the
// shape an external embedder would supply.
type mockEnricher struct {
	event *calendar.Event
	calls int
}

func (m *mockEnricher) Enrich(_ context.Context, in calendar.MatchInput) (*calendar.Event, error) {
	m.calls++
	return m.event, nil
}

var _ calendar.Enricher = (*mockEnricher)(nil)

type nopResolver struct{ calls int }

func (r *nopResolver) ResolveParticipants(context.Context, *calendar.Event) error {
	r.calls++
	return nil
}

// newCalendarApp is an app whose store holds one session titled title,
// matching nothing until given an enricher, its matches cached in a
// temporary folder.
func newCalendarApp(t *testing.T, title string) *App {
	t.Helper()
	a := NewApp()
	a.store = session.NewStore(t.TempDir())
	a.cal = icalendar.NewService(icalendar.NewStore(t.TempDir()), io.Discard)
	if err := a.store.Save(&session.Session{ID: "s1", Title: title, Platform: "Teams", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return a
}

// TestSetCalendarReachesTheService covers the embedder seam: SetCalendar
// and SetCalendarParticipantResolver are what matching then uses.
func TestSetCalendarReachesTheService(t *testing.T) {
	a := newCalendarApp(t, "Teams Meeting 2026-11-06 10:02")
	e := &mockEnricher{event: &calendar.Event{Title: "Analytical engines"}}
	r := &nopResolver{}
	a.SetCalendar(e)
	a.SetCalendarParticipantResolver(r)
	sess, _ := a.store.Load("s1")
	a.cal.MatchLater(context.Background(), sess, "")()
	if e.calls != 1 || r.calls != 1 {
		t.Errorf("enricher calls %d, resolver calls %d", e.calls, r.calls)
	}
	a.SetCalendar(nil)
	if a.cal.Enabled() {
		t.Error("SetCalendar(nil) left matching on")
	}
}

// TestMatchedEventShownEverywhere: a session Tomoe matched is listed,
// loaded and exported under the event's title, with the event attached;
// session.json keeps its own title.
func TestMatchedEventShownEverywhere(t *testing.T) {
	a := newCalendarApp(t, "Teams Meeting 2026-11-06 10:02")
	a.SetCalendar(&mockEnricher{event: &calendar.Event{Title: "Analytical engines"}})
	sess, _ := a.store.Load("s1")
	a.cal.MatchSession(context.Background(), sess, "")

	list, err := a.GetSessionList()
	if err != nil || len(list) != 1 || list[0].Title != "Analytical engines" || list[0].CalendarEvent == nil {
		t.Fatalf("GetSessionList = %+v (%v)", list, err)
	}
	loaded, err := a.LoadSession("s1")
	if err != nil || loaded.Title != "Analytical engines" || loaded.CalendarEvent.Title != "Analytical engines" {
		t.Fatalf("LoadSession = %+v (%v)", loaded, err)
	}
	md, err := a.ExportSession("s1", "markdown")
	if err != nil || !strings.Contains(md, "Analytical engines") {
		t.Errorf("export doesn't carry the event's title (%v):\n%s", err, md)
	}
	if stored, _ := a.store.Load("s1"); stored.Title != "Teams Meeting 2026-11-06 10:02" {
		t.Errorf("session.json title = %q, want it unchanged", stored.Title)
	}

	// Sent back unchanged (only the platform edited), the event's title
	// isn't a rename; a new title is the user's, and wins.
	if err := a.UpdateSession("s1", "Analytical engines", "Zoom"); err != nil {
		t.Fatal(err)
	}
	if stored, _ := a.store.Load("s1"); stored.TitleSet || stored.Platform != "Zoom" {
		t.Errorf("after a platform edit: %+v", stored)
	}
	if err := a.UpdateSession("s1", "Our notes", ""); err != nil {
		t.Fatal(err)
	}
	if loaded, _ := a.LoadSession("s1"); loaded.Title != "Our notes" || loaded.CalendarEvent == nil {
		t.Errorf("after a rename: %q, event %+v", loaded.Title, loaded.CalendarEvent)
	}
}

// TestDeleteSessionForgetsTheMatch: attendee data isn't kept for a
// deleted meeting.
func TestDeleteSessionForgetsTheMatch(t *testing.T) {
	a := newCalendarApp(t, "T")
	a.SetCalendar(&mockEnricher{event: &calendar.Event{Title: "Analytical engines"}})
	sess, _ := a.store.Load("s1")
	a.cal.MatchSession(context.Background(), sess, "")
	if err := a.DeleteSession("s1"); err != nil {
		t.Fatal(err)
	}
	if a.cal.Matched("s1") != nil {
		t.Error("the match outlived its session")
	}
}

// TestGetConfigHidesSecrets: the frontend gets ${VAR} and $(command) as
// written, never what they fetched; the app keeps using the fetched value.
func TestGetConfigHidesSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[calendar]\nenabled = true\n\n[calendar.jev]\napi_key = \"$(echo czNjcmV0 | base64 -d)\"\n\n" +
		"[calendar.participant_resolver]\nurl = \"http://127.0.0.1:9/r\"\nauth_header = \"Bearer $(echo czNjcmV0 | base64 -d)\"\n\n" +
		"[[calendar.ical]]\nname = \"Personal\"\nurl = \"https://example.com/$(echo s3cret).ics\"\n\n" +
		"[[calendar.plugin]]\nname = \"work\"\nsettings = { token = \"$(echo s3cret)\" }\n\n" +
		"[[publish]]\nname = \"mark\"\nsettings = { pat = \"$(echo czNjcmV0 | base64 -d)\" }\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.cfg = cfg
	data, err := json.Marshal(a.GetConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{`"s3cret"`, "Bearer s3cret", "example.com/s3cret.ics"} {
		if strings.Contains(string(data), leak) {
			t.Errorf("GetConfig hands the frontend a fetched secret (%s):\n%s", leak, data)
		}
	}
	if !strings.Contains(string(data), "$(echo czNjcmV0 | base64 -d)") {
		t.Errorf("GetConfig lost the reference:\n%s", data)
	}
	if !strings.Contains(string(data), "$(echo s3cret)") {
		t.Errorf("GetConfig lost the ICS URL's reference:\n%s", data)
	}
	if a.cfg.Calendar.Jev.APIKey != "s3cret" || a.cfg.Calendar.ICal[0].URL != "https://example.com/s3cret.ics" {
		t.Errorf("the app's own config = %q, want the fetched key", a.cfg.Calendar.Jev.APIKey)
	}
}
