package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// TestSavedHintsSnapToTomoesMatch: a name misread from the meeting window
// snaps to the spelling of someone invited to the event Tomoe matched the
// meeting to, as it does for a companion app's calendar.json.
func TestSavedHintsSnapToTomoesMatch(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	look := `{"id":1,"time":"` + start.Add(30*time.Second).Format(time.RFC3339) + `","stage":"read","detail":"","usable":true,"name":"Ada Lovelase","from_cache":true,"cost":{}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "looks.jsonl"), []byte(look), 0o644); err != nil {
		t.Fatal(err)
	}
	sess := &session.Session{ID: "s1", CreatedAt: start}

	if hints := savedHints(dir, sess, true); len(hints) != 1 || hints[0].Name != "Ada Lovelase" {
		t.Fatalf("no calendar: hints = %+v", hints)
	}
	if err := icalendar.DefaultStore().Save(&icalendar.CachedMatch{SessionID: "s1", CalendarEvent: &calendar.Event{
		Title: "Analytical engines", Participants: []calendar.Participant{{Name: "Ada Lovelace"}, {Name: "Alan Turing"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if hints := savedHints(dir, sess, true); len(hints) != 1 || hints[0].Name != "Ada Lovelace" {
		t.Errorf("with Tomoe's match: hints = %+v", hints)
	}
	if hints := savedHints(dir, sess, false); hints[0].Name != "Ada Lovelase" {
		t.Errorf("snapping off: hints = %+v", hints)
	}
}
