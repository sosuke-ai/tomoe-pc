package videohint

import (
	"strings"

	"github.com/sosuke-ai/tomoe-pc/internal/meetingtitle"
)

// meetingNameFromWindow is the meeting a look's window is titled for,
// or "" when the window isn't a meeting app's meeting window. window is
// "<app> — <title>" (see Look.Window), e.g. "Microsoft Teams — Planning
// sync | Microsoft Teams" -> "Planning sync". A 1:1 call's window is
// titled for the other person ("Microsoft Teams — Kai Moreno"), which is
// kept: it names the call as well as a meeting title would.
func meetingNameFromWindow(window string) string {
	app, title, ok := strings.Cut(window, " — ")
	if !ok {
		return "" // the app alone, no window title
	}
	// Only a meeting app's own window: a browser or other app the
	// watcher was pointed at is titled for whatever page it shows.
	app = strings.ToLower(app)
	if !strings.Contains(app, "teams") && !strings.Contains(app, "zoom") {
		return ""
	}
	return meetingtitle.Clean(title)
}

// MeetingTitle is the meeting's name as its window was titled in most of
// looks (cleaned up by meetingNameFromWindow; windows that aren't a
// meeting are passed over), or "" when no look shows one. A tie goes to
// the name seen first.
func MeetingTitle(looks []Look) string {
	counts := map[string]int{}
	var order []string
	for _, l := range looks {
		name := meetingNameFromWindow(l.Window)
		if name == "" {
			continue
		}
		if counts[name] == 0 {
			order = append(order, name)
		}
		counts[name]++
	}
	best := ""
	for _, name := range order {
		if counts[name] > counts[best] {
			best = name
		}
	}
	return best
}
