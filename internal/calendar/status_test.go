package calendar

import (
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
)

func TestDescribe(t *testing.T) {
	if got := Describe(config.CalendarConfig{Enabled: true}, nil); got != nil {
		t.Errorf("nothing configured: %v", got)
	}
	t.Setenv("PATH", t.TempDir())
	days := NewDayCache(t.TempDir())
	if err := days.Save(&Day{Source: "work", Date: time.Now().Format(dateLayout), FetchedAt: time.Now(), Events: nil}); err != nil {
		t.Fatal(err)
	}
	cfg := config.CalendarConfig{
		Enabled: true,
		ICal:    []config.ICalConfig{{Name: "Personal", URL: "https://example.com/p.ics"}},
		Plugins: []config.CalendarPluginConfig{
			{Name: "work", Command: "/opt/tomoe-calendar-work", Settings: map[string]any{"t": "$(never run)"}},
			{Name: "team"},
			{Name: "fresh", Command: "/opt/x"},
		},
	}
	got := strings.Join(Describe(cfg, days), "\n")
	for _, want := range []string{
		"Calendar:    on",
		"Personal: ICS feed",
		"work: plug-in /opt/tomoe-calendar-work, today 0 event(s), asked ",
		"team: plug-in tomoe-calendar-team isn't installed",
		"fresh: plug-in /opt/x, today not asked yet",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("status doesn't say %q:\n%s", want, got)
		}
	}
	cfg.Enabled = false
	if got := Describe(cfg, days); len(got) != 1 || !strings.Contains(got[0], "off") {
		t.Errorf("off: %v", got)
	}
}
