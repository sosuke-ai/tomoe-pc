// Package meetingtitle reads a meeting's name from its window's title:
// "Planning sync | Microsoft Teams" is "Planning sync". The meeting-window
// watcher (internal/videohint) names saved sessions with it, and calendar
// matching compares it with event titles. Its own package so both can use
// it without importing each other.
package meetingtitle

import (
	"regexp"
	"strings"
)

// Window titles the meeting app adds around a meeting's name, removed
// before the name is used.
var (
	prefixes = []string{"Meeting join |", "Meeting compact view |"}
	suffixes = []string{"| Microsoft Teams", "| Pinned window"}
)

// Window titles that aren't a meeting: the app's other screens and
// helper windows. notMeeting must match the whole (cleaned) title,
// notMeetingPrefixes its start; both ignore case.
var (
	notMeeting = []string{
		"Calendar", "Sharing Indicator", "Microsoft Teams", "teams.microsoft.com/v2/",
		"Zoom Meeting", "Zoom Workplace", "Zoom",
	}
	notMeetingPrefixes = []string{"Calendar |", "Chat |", "Search |"}
)

// browserSuffix is what a browser adds after a page's title: " - Google
// Chrome", " — Mozilla Firefox", " - Work - Microsoft Edge" (a profile's
// name, then the browser).
var browserSuffix = regexp.MustCompile(`(?i)\s+[-–—]\s+(?:[^-–—]+\s+[-–—]\s+)?(?:google chrome|chromium|mozilla firefox|firefox|microsoft\x{200b}?\s*edge|brave)\s*$`)

// Clean is the meeting a window titled title is for, with the app's (and
// a browser's) additions removed, or "" when the window isn't a meeting
// (the app's calendar, chat or search, a helper window).
func Clean(title string) string {
	t := strings.TrimSpace(browserSuffix.ReplaceAllString(title, ""))
	for changed := true; changed; {
		changed = false
		for _, p := range prefixes {
			if len(t) >= len(p) && strings.EqualFold(t[:len(p)], p) {
				t, changed = strings.TrimSpace(t[len(p):]), true
			}
		}
		for _, s := range suffixes {
			if len(t) >= len(s) && strings.EqualFold(t[len(t)-len(s):], s) {
				t, changed = strings.TrimSpace(t[:len(t)-len(s)]), true
			}
		}
	}
	if t == "" {
		return ""
	}
	for _, n := range notMeeting {
		if strings.EqualFold(t, n) {
			return ""
		}
	}
	for _, p := range notMeetingPrefixes {
		if len(t) >= len(p) && strings.EqualFold(t[:len(p)], p) {
			return ""
		}
	}
	return t
}
