package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// TestShowCalendar: `tomoe calendar --date` lists every source's events
// for the day, matches that day's recordings as it goes, and says which
// recording went with which event. Every name in it is made up.
func TestShowCalendar(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))

	day := time.Date(2026, 11, 28, 0, 0, 0, 0, time.Local)
	at := func(hh, mm int) string {
		return day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute).Format(time.RFC3339)
	}
	plug := filepath.Join(home, "tomoe-calendar-work")
	answer := `{"version":1,"events":[
	  {"event_id":"e1","title":"Analytical engines","start_time":"` + at(10, 0) + `","end_time":"` + at(10, 30) + `","platform":"Teams",
	   "participants":[{"name":"Ada Lovelace"},{"name":"Alan Turing"}]},
	  {"event_id":"e2","title":"Lunch talk","start_time":"` + at(12, 0) + `","end_time":"` + at(13, 0) + `","status":"cancelled"},
	  {"event_id":"e4","title":"Loom demo","start_time":"` + at(10, 0) + `","end_time":"` + at(10, 30) + `","my_response":"declined"},
	  {"event_id":"e3","title":"Out of office","start_time":"` + at(0, 0) + `","end_time":"` + day.AddDate(0, 0, 1).Format(time.RFC3339) + `","all_day":true}]}`
	if err := os.WriteFile(plug, []byte("#!/bin/sh\ncat >/dev/null\ncat <<'JSON'\n"+answer+"\nJSON\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config.Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[calendar]\nenabled = true\n\n[[calendar.plugin]]\nname = \"work\"\ncommand = \"" + plug + "\"\n"
	if err := os.WriteFile(config.Path(), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	store := session.NewStore(config.SessionDir())
	for _, s := range []*session.Session{
		{ID: "aaaa0000-0000-4000-8000-000000000001", Title: "Teams Meeting 2026-11-28 10:01", Platform: "Teams",
			CreatedAt: day.Add(10*time.Hour + time.Minute), Duration: 1500},
		{ID: "bbbb0000-0000-4000-8000-000000000002", Title: "Session 2026-11-28 15:00", CreatedAt: day.Add(15 * time.Hour), Duration: 40},
		{ID: "cccc0000-0000-4000-8000-000000000003", Title: "Another day", CreatedAt: day.AddDate(0, 0, 1).Add(10 * time.Hour)},
	} {
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}

	var out, log bytes.Buffer
	if err := showCalendar(context.Background(), &out, &log, "2026-11-28", false); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"Saturday 28 November 2026",
		"work (plug-in, asked ",
		"10:00-10:30   Analytical engines · Teams · 2 invited",
		`recorded: 10:01, 25 min  "Analytical engines"  (aaaa0000)`,
		"Lunch talk · cancelled",
		"Loom demo · you declined",
		"all day       Out of office",
		"Recordings not matched to an event",
		`15:00, 40 s  "Session 2026-11-28 15:00"  (bbbb0000)`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output doesn't have %q:\n%s\nlog:\n%s", want, got, log.String())
		}
	}
	if strings.Contains(got, "Another day") {
		t.Errorf("listed another day's recording:\n%s", got)
	}

	// Off: says how to turn it on.
	if err := os.WriteFile(config.Path(), []byte("[calendar]\nenabled = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := showCalendar(context.Background(), &out, &log, "", false); err != nil || !strings.Contains(out.String(), "No calendar is set up") {
		t.Errorf("calendar off: %v\n%s", err, out.String())
	}
}
