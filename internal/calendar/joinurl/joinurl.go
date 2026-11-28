// Package joinurl finds a meeting's join link (Meet, Zoom, Teams, Webex) in
// text: a meeting window's title, or a calendar event's location and
// description. Its own package so calendar sources and the matcher can
// share it without importing each other.
package joinurl

import "regexp"

// patterns catch the join URLs of the meeting apps Tomoe knows.
var patterns = []*regexp.Regexp{
	regexp.MustCompile(`https?://meet\.google\.com/[a-zA-Z0-9\-]+`),
	regexp.MustCompile(`https?://[a-zA-Z0-9\-]*\.?zoom\.us/j/[0-9]+(?:\?pwd=[^\s"<>]*)?`),
	regexp.MustCompile(`https?://teams\.microsoft\.com/l/meetup-join/[^\s"<>]+`),
	regexp.MustCompile(`https?://[a-zA-Z0-9\-]*\.?webex\.com/(?:meet|j)/[^\s"<>]+`),
}

// Find returns the first join URL in text, or "" if there is none.
func Find(text string) string {
	for _, re := range patterns {
		if m := re.FindString(text); m != "" {
			return m
		}
	}
	return ""
}
