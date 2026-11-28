package calendar

import (
	"fmt"
	"strings"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/plugin"
)

// Describe is one line per configured calendar source for `tomoe status`:
// what it is and, for a plug-in, what it said about today. It runs nothing
// and expands no settings; days come from days (nil: the default cache).
// Nil when no calendar is configured.
func Describe(cfg config.CalendarConfig, days *DayCache) []string {
	if len(cfg.ICal) == 0 && len(cfg.Plugins) == 0 {
		return nil
	}
	if !cfg.Enabled {
		return []string{"Calendar:    off ([calendar] enabled = false)"}
	}
	if days == nil {
		days = NewDayCache(DefaultDayCacheDir())
	}
	lines := []string{"Calendar:    on"}
	sources := cfg.Sources()
	uses := func(kind string) bool {
		for _, s := range sources {
			if s == kind {
				return true
			}
		}
		return false
	}
	if uses("ical") {
		for _, e := range cfg.ICal {
			if err := e.Unresolved(); err != nil {
				lines = append(lines, fmt.Sprintf("  %s: ICS feed, left out: couldn't expand %v", e.Name, err))
				continue
			}
			lines = append(lines, fmt.Sprintf("  %s: ICS feed", e.Name))
		}
	}
	if uses("plugin") {
		today := time.Now().Format(dateLayout)
		for _, e := range cfg.Plugins {
			lines = append(lines, "  "+describePlugin(e, days, today))
		}
	}
	return lines
}

func describePlugin(e config.CalendarPluginConfig, days *DayCache, today string) string {
	if !ValidSourceName(e.Name) {
		return fmt.Sprintf("%q: left out (a name is letters, digits, '-' and '_')", e.Name)
	}
	if err := e.Unresolved(); err != nil {
		return fmt.Sprintf("%s: plug-in left out: couldn't expand %v", e.Name, err)
	}
	var what string
	switch {
	case e.Kind != "" && e.Kind != KindCommand:
		what = "plug-in of kind " + e.Kind
	case strings.TrimSpace(e.Command) != "":
		what = "plug-in " + e.Command
	default:
		path, err := plugin.Find(PluginExecutable(e.Name))
		if err != nil {
			return fmt.Sprintf("%s: plug-in %s isn't installed", e.Name, PluginExecutable(e.Name))
		}
		what = "plug-in " + path
	}
	d, err := days.Load(e.Name, today)
	switch {
	case err != nil:
		return fmt.Sprintf("%s: %s, today unreadable: %v", e.Name, what, err)
	case d == nil:
		return fmt.Sprintf("%s: %s, today not asked yet", e.Name, what)
	default:
		return fmt.Sprintf("%s: %s, today %d event(s), asked %s", e.Name, what, len(d.Events), d.FetchedAt.In(time.Local).Format("15:04"))
	}
}
