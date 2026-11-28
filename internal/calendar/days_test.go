package calendar

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
)

// cacheDays writes an empty cached day for source on each date.
func cacheDays(t *testing.T, days *DayCache, source string, dates ...string) {
	t.Helper()
	for _, d := range dates {
		if err := days.Save(&Day{Source: source, Date: d, FetchedAt: time.Now(), Events: []calendar.Event{}}); err != nil {
			t.Fatal(err)
		}
	}
}

func cached(days *DayCache, source, date string) bool {
	d, _ := days.Load(source, date)
	return d != nil
}

func TestPruneKeepsKeepDays(t *testing.T) {
	days := NewDayCache(t.TempDir())
	// Today is 2026-11-28: with keep_days 7, the 21st is kept, the 20th goes.
	cacheDays(t, days, "work", "2026-11-19", "2026-11-20", "2026-11-21", "2026-11-28", "2026-11-29")
	removed, err := days.Prune("2026-11-28", 7)
	if err != nil || removed != 2 {
		t.Fatalf("Prune = %d, %v; want 2 removed", removed, err)
	}
	for date, want := range map[string]bool{"2026-11-19": false, "2026-11-20": false, "2026-11-21": true, "2026-11-28": true, "2026-11-29": true} {
		if cached(days, "work", date) != want {
			t.Errorf("%s cached = %v, want %v", date, !want, want)
		}
	}
	// keep_days 1: only yesterday and later.
	if removed, _ := days.Prune("2026-11-28", 1); removed != 1 || cached(days, "work", "2026-11-21") {
		t.Errorf("keep_days 1 removed %d", removed)
	}
	// Nothing cached yet is no error.
	if _, err := NewDayCache(filepath.Join(t.TempDir(), "none")).Prune("2026-11-28", 7); err != nil {
		t.Error(err)
	}
}

func TestPruneUnconfiguredSourcesAndRefetchNotes(t *testing.T) {
	dir := t.TempDir()
	days := NewDayCache(dir)
	// A source no longer in config: old days only, an old refetch note.
	cacheDays(t, days, "gone", "2026-11-01", "2026-11-02")
	if err := days.NoteRefetch("gone", time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	// A source with an old refetch note but a day still kept.
	cacheDays(t, days, "work", "2026-11-10", "2026-11-27")
	if err := days.NoteRefetch("work", time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	// A source whose refetch note is recent, its days all old.
	cacheDays(t, days, "team", "2026-11-03")
	if err := days.NoteRefetch("team", time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	// Nothing else is touched.
	other := filepath.Join(dir, "work", "notes.txt")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	removed, err := days.Prune("2026-11-28", 7)
	if err != nil || removed != 4 {
		t.Fatalf("Prune = %d, %v; want 4 removed", removed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "gone")); !os.IsNotExist(err) {
		t.Errorf("the unconfigured source's emptied folder is still there: %v", err)
	}
	if !days.LastRefetch("work").IsZero() || !cached(days, "work", "2026-11-27") {
		t.Errorf("work: refetch note %v, kept day %v", days.LastRefetch("work"), cached(days, "work", "2026-11-27"))
	}
	if days.LastRefetch("team").IsZero() {
		t.Error("a recent refetch note was removed")
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a file that isn't a day was touched: %v", err)
	}
}

func TestPruneAtStartAndRollover(t *testing.T) {
	f := newFakePlugin(t)
	f.answer()
	clk := &fakeClock{t: at(23, 58)} // 2026-11-28
	days := NewDayCache(t.TempDir())
	cacheDays(t, days, "work", "2026-11-20", "2026-11-21")
	cacheDays(t, days, "gone", "2026-11-15")
	s, _ := pluginService(t, clk, days, entry("work", f))
	s.rollover = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)

	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor("the start prune", func() bool { return !cached(days, "work", "2026-11-20") && !cached(days, "gone", "2026-11-15") })
	if !cached(days, "work", "2026-11-21") {
		t.Error("today−7 was pruned at start")
	}
	clk.set(at(0, 1).AddDate(0, 0, 1)) // midnight: now the 21st is today−8
	waitFor("the rollover prune", func() bool { return !cached(days, "work", "2026-11-21") })
}

func TestOldDayIsUsedButNotCached(t *testing.T) {
	f := newFakePlugin(t)
	f.answer(map[string]any{"title": "Engines", "start_time": "2026-11-20T10:00:00-05:00", "end_time": "2026-11-20T10:30:00-05:00",
		"platform": "Teams", "participant_count": 3})
	s, log := pluginService(t, &fakeClock{t: at(9, 0)}, nil, entry("work", f)) // today 2026-11-28
	// Re-matching a recording from 8 days ago: the day is asked for and used...
	rec := meeting("s1", time.Date(2026, 11, 20, 10, 1, 0, 0, toronto))
	if ev := s.MatchSession(context.Background(), rec, ""); ev == nil || ev.Title != "Engines" {
		t.Fatalf("match = %+v\n%s", ev, log.String())
	}
	// ...but not kept.
	if cached(s.days, "work", "2026-11-20") {
		t.Error("a day older than keep_days was cached")
	}
	if !strings.Contains(log.String(), "older than keep_days: not cached") {
		t.Errorf("log:\n%s", log.String())
	}
	// `tomoe calendar --date` likewise.
	if d, err := s.Day(context.Background(), "2026-11-20", false); err != nil || len(d[0].Events) != 1 || cached(s.days, "work", "2026-11-20") {
		t.Errorf("Day = %+v, %v", d, err)
	}
	// today−7 is still within keep_days, and is cached.
	if _, err := s.plugins[0].Ensure(context.Background(), "2026-11-21"); err != nil || !cached(s.days, "work", "2026-11-21") {
		t.Errorf("today−7: %v, cached %v", err, cached(s.days, "work", "2026-11-21"))
	}
}

func TestPruneFailureIsOnlyLogged(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any folder")
	}
	f := newFakePlugin(t)
	f.answer(event("Analytical engines", 10, 0, map[string]any{"platform": "Teams"}))
	days := NewDayCache(t.TempDir())
	cacheDays(t, days, "stuck", "2026-11-01")
	stuck := filepath.Join(days.dir, "stuck")
	if err := os.Chmod(stuck, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stuck, 0o700) })

	clk := &fakeClock{t: at(9, 0)}
	s, log := pluginService(t, clk, days, entry("work", f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx) // starts anyway...
	deadline := time.Now().Add(5 * time.Second)
	for !cached(days, "work", "2026-11-28") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !cached(days, "work", "2026-11-28") {
		t.Fatalf("today wasn't fetched after a failed prune:\n%s", log.String())
	}
	if !strings.Contains(log.String(), "calendar: pruning the day cache:") {
		t.Errorf("the failure wasn't logged:\n%s", log.String())
	}
	// ...and saves still match.
	if ev := s.MatchSession(context.Background(), meeting("s1", at(10, 2)), ""); ev == nil {
		t.Error("no match after a failed prune")
	}
}

func TestKeepDaysSetting(t *testing.T) {
	for _, tt := range []struct {
		set, want int
		logged    bool
	}{{7, 7, false}, {30, 30, false}, {365, 365, false}, {0, 7, true}, {400, 7, true}, {-2, 7, true}} {
		log := &syncLog{}
		s := NewService(NewStore(t.TempDir()), log)
		s.days = NewDayCache(t.TempDir())
		s.Configure(config.CalendarConfig{Enabled: true, KeepDays: tt.set})
		if s.keepDays != tt.want || strings.Contains(log.String(), "keep_days") != tt.logged {
			t.Errorf("keep_days %d: kept %d, log %q", tt.set, s.keepDays, log.String())
		}
	}
	if config.DefaultConfig().Calendar.KeepDays != 7 {
		t.Error("the default isn't 7")
	}
}
