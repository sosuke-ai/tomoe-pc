package calendar

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
)

// TestExamplePlugin runs the repository's sample plug-in
// (plugins/calendar-example) through the real "command" source: it is
// what the docs point people at, so it must keep speaking the protocol.
func TestExamplePlugin(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	exe, err := filepath.Abs(filepath.Join("..", "..", "plugins", "calendar-example", "tomoe-calendar-example"))
	if err != nil {
		t.Fatal(err)
	}
	events := filepath.Join(t.TempDir(), "events.json")
	if err := os.WriteFile(events, []byte(`{"events": [
	  {"event_id": "e1", "title": "Analytical engines review", "start_time": "2026-11-28T10:00:00-05:00", "end_time": "2026-11-28T10:30:00-05:00",
	   "platform": "Teams", "participants": [{"name": "Ada Lovelace", "email": "ada@example.com"}, {"name": "Alan Turing"}]},
	  {"event_id": "e2", "title": "The next day", "start_time": "2026-11-29T10:00:00-05:00", "end_time": "2026-11-29T10:30:00-05:00"}
	]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, log := pluginService(t, &fakeClock{t: at(9, 0)}, nil, config.CalendarPluginConfig{
		Name: "example", Command: exe, Settings: map[string]any{"file": events},
	})
	if len(s.plugins) != 1 {
		t.Fatalf("no source:\n%s", log.String())
	}
	day, err := s.plugins[0].Ensure(context.Background(), "2026-11-28")
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if len(day.Events) != 1 || day.Events[0].Title != "Analytical engines review" || day.Events[0].ParticipantCount != 2 {
		t.Errorf("events = %+v", day.Events)
	}
	if ev := s.MatchSession(context.Background(), meeting("s1", at(10, 1)), ""); ev == nil || ev.EventID != "e1" {
		t.Errorf("match = %+v", ev)
	}

	// No settings.file: it fails, saying why.
	bad, _ := pluginService(t, &fakeClock{t: at(9, 0)}, nil, config.CalendarPluginConfig{Name: "example", Command: exe})
	if _, err := bad.plugins[0].Ensure(context.Background(), "2026-11-28"); err == nil || err.Error() != "exited with status 1: settings.file isn't set: name the JSON file of events" {
		t.Errorf("err = %v", err)
	}
}
