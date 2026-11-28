package calendar

import (
	"strings"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
)

// scoringConfig captures the tunables passed from CalendarConfig into the
// matcher without dragging the whole config package as a dependency.
type scoringConfig struct {
	startWindow    time.Duration
	endBounded     bool
	scoreThreshold int
}

// score returns a 0-100 score for candidate against the session inputs.
// See docs/calendar-integration-tech-brief.md §6.5 for the rationale.
//
//	Start-time alignment: up to 30 (full within 2 minutes, then linear falloff to startWindow)
//	Meeting URL match:    20 (all-or-nothing when a URL substring matches)
//	Platform hint:        10 (Meet/Teams/Zoom host detected in DESCRIPTION/LOCATION)
//
// Jev topic adjudication (Phase 2) adds up to 40 more on top when enabled.
func score(candidate calendar.Event, in calendar.MatchInput, cfg scoringConfig) int {
	total := 0
	total += scoreStartAlignment(candidate.StartTime, in.StartTime, cfg.startWindow)
	total += scoreURL(candidate, in.MeetingURL)
	total += scorePlatformHint(candidate, in.Platform)
	if total < 0 {
		total = 0
	}
	if total > 100 {
		total = 100
	}
	return total
}

func scoreStartAlignment(candidateStart, sessionStart time.Time, window time.Duration) int {
	if candidateStart.IsZero() || sessionStart.IsZero() || window <= 0 {
		return 0
	}
	lag := sessionStart.Sub(candidateStart)
	if lag < 0 {
		lag = -lag
	}
	if lag > window {
		return 0
	}
	// Full marks within fullAlignment of the event's start (people join a
	// minute or two early or late), then linear falloff to 0 at window.
	if lag <= fullAlignment || window <= fullAlignment {
		return 30
	}
	ratio := float64(window-lag) / float64(window-fullAlignment)
	return int(30 * ratio)
}

// fullAlignment is how far a recording may start from its event's start and
// still score full start alignment.
const fullAlignment = 2 * time.Minute

func scoreURL(candidate calendar.Event, sessionURL string) int {
	if sessionURL == "" {
		return 0
	}
	// The candidate's URL is populated by the provider (from LOCATION or
	// DESCRIPTION when a join URL is detectable). Substring match on
	// either direction covers "sessionURL is in the event body" and vice
	// versa.
	if candidate.MeetingURL != "" &&
		(strings.Contains(candidate.MeetingURL, sessionURL) ||
			strings.Contains(sessionURL, candidate.MeetingURL)) {
		return 20
	}
	return 0
}

// platformHosts maps Tomoe's detected platform strings to a URL host
// fragment that would appear inside an event body if the meeting is on
// that platform.
var platformHosts = map[string]string{
	"Teams": "teams.microsoft.com",
	"Meet":  "meet.google.com",
	"Zoom":  "zoom.us",
	"Webex": "webex.com",
	"Slack": "slack.com",
}

func scorePlatformHint(candidate calendar.Event, platform string) int {
	if platform == "" {
		return 0
	}
	if candidate.Platform != "" && strings.EqualFold(candidate.Platform, platform) {
		return 10 // the source says which app the meeting is on
	}
	host, ok := platformHosts[platform]
	if !ok {
		return 0
	}
	haystack := strings.ToLower(candidate.MeetingURL + " " + candidate.Title)
	if strings.Contains(haystack, host) {
		return 10
	}
	return 0
}

// matchMargin is how far the top candidate must lead the next for a score
// to decide between several.
const matchMargin = 10

// decide is the top candidate when it clears threshold and leads the next
// by matchMargin, or nil: of several plausible events, none is picked on a
// near tie. lead is set on the one returned.
func decide(candidates []scoredEvent, threshold int) *scoredEvent {
	if len(candidates) == 0 {
		return nil
	}
	top, second := -1, -1
	for i := range candidates {
		switch {
		case top < 0 || candidates[i].total > candidates[top].total:
			top, second = i, top
		case second < 0 || candidates[i].total > candidates[second].total:
			second = i
		}
	}
	best := candidates[top]
	best.lead = best.total
	if second >= 0 {
		best.lead = best.total - candidates[second].total
	}
	if best.total < threshold || best.lead < matchMargin {
		return nil
	}
	return &best
}

// scoredEvent pairs an event with its heuristic score and the source
// Provider name (used for logs and to set Event.Provider).
type scoredEvent struct {
	event    calendar.Event
	total    int
	provider string
	lead     int // points ahead of the next candidate (set by decide)
}

// longestMeeting is how long before a recording's start an event may have
// begun and still be under way when the recording started.
const longestMeeting = 12 * time.Hour

// candidateWindow computes the [from, to] window a provider should list
// events in for a given session, given the configured start-window and
// end-window-bound settings. It reaches back far enough to take in a
// meeting already under way when the recording started.
func candidateWindow(sessionStart time.Time, startWindow time.Duration, endBounded bool) (from, to time.Time) {
	from = sessionStart.Add(-max(startWindow, longestMeeting))
	if endBounded {
		to = sessionStart.Add(startWindow).Add(2 * time.Hour) // typical max meeting run-over
	} else {
		to = sessionStart.Add(24 * time.Hour) // effectively unbounded for one session
	}
	return from, to
}
