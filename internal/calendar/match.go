package calendar

import (
	"strings"
	"time"
	"unicode"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/meetingtitle"
)

// scoringConfig captures the tunables passed from CalendarConfig into the
// matcher without dragging the whole config package as a dependency.
type scoringConfig struct {
	startWindow    time.Duration
	endBounded     bool
	scoreThreshold int
}

// score returns a 0-100 score for candidate against the session inputs.
// See docs/calendar-integration-tech-brief.md §6.5 and §6.11 for the
// rationale.
//
//	Start-time alignment: up to 30 (full within 2 minutes, then linear falloff to startWindow)
//	Meeting URL match:    20 (all-or-nothing when a URL substring matches)
//	Platform hint:        10 (the event's platform, or its join URL's host)
//	Window title:         up to 30 (the meeting window's title is much like the event's)
//	Coverage:             up to 20 (how much of the event the recording covers)
//
// Jev topic adjudication (Phase 2) adds up to 40 more on top when enabled.
func score(candidate calendar.Event, in calendar.MatchInput, cfg scoringConfig) int {
	total := 0
	total += scoreStartAlignment(candidate.StartTime, in.StartTime, cfg.startWindow)
	total += scoreURL(candidate, in.MeetingURL)
	total += scorePlatformHint(candidate, in.Platform)
	total += scoreTitle(candidate, in.WindowTitle)
	total += scoreCoverage(candidate, in)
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
	// evidence is how the meeting window names the event (ReasonJoinURL,
	// ReasonWindowTitle), or "".
	evidence string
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

// overlap is how a recording and an event overlap in time.
type overlap struct {
	known    bool          // the recording's end is known
	overlap  time.Duration // |[rec start, rec end) ∩ [event start, event end)|
	coverage float64       // overlap / the event's length
	share    float64       // overlap / the recording's length
}

// overlapOf is how the recording in overlaps ev; not known when the
// recording has no end (or ev no length).
func overlapOf(ev calendar.Event, in calendar.MatchInput) overlap {
	if in.EndTime.IsZero() || !in.EndTime.After(in.StartTime) || !ev.EndTime.After(ev.StartTime) {
		return overlap{}
	}
	from, to := in.StartTime, in.EndTime
	if ev.StartTime.After(from) {
		from = ev.StartTime
	}
	if ev.EndTime.Before(to) {
		to = ev.EndTime
	}
	o := overlap{known: true}
	if to.After(from) {
		o.overlap = to.Sub(from)
	}
	o.coverage = float64(o.overlap) / float64(ev.EndTime.Sub(ev.StartTime))
	o.share = float64(o.overlap) / float64(in.EndTime.Sub(in.StartTime))
	return o
}

// scoreCoverage is up to 20 points for how much of the event the recording
// covers; 0 when the recording's end isn't known.
func scoreCoverage(candidate calendar.Event, in calendar.MatchInput) int {
	o := overlapOf(candidate, in)
	if !o.known {
		return 0
	}
	return int(20*o.coverage + 0.5)
}

// Title likeness: the meeting window's title (cleaned of the app's
// additions, see meetingtitle.Clean) against the event's, as the overlap
// of their words (Dice coefficient), case, punctuation and emoji aside,
// and words that name no meeting in particular ("meeting", "Teams") left
// out. Under minTitleLikeness it adds nothing; strongTitle points and
// more (a likeness of two thirds) make an event a candidate on its own.
const (
	minTitleLikeness = 0.5
	strongTitle      = 20
)

// scoreTitle is up to 30 points for how much the meeting window's title is
// like the event's; 0 without a window title, or for a weak likeness.
func scoreTitle(candidate calendar.Event, windowTitle string) int {
	if windowTitle == "" {
		return 0
	}
	name := meetingtitle.Clean(windowTitle)
	if name == "" {
		return 0
	}
	l := titleLikeness(name, candidate.Title)
	if l < minTitleLikeness {
		return 0
	}
	return int(30*l + 0.5)
}

// titleLikeness is the Dice coefficient of a and b's words (see
// titleWords): 1 for the same words, 0 for none in common.
func titleLikeness(a, b string) float64 {
	wa, wb := titleWords(a), titleWords(b)
	if len(wa) == 0 || len(wb) == 0 {
		return 0
	}
	common := 0
	for w := range wa {
		if wb[w] {
			common++
		}
	}
	return 2 * float64(common) / float64(len(wa)+len(wb))
}

// genericWords name no meeting in particular.
var genericWords = map[string]bool{
	"meeting": true, "meetings": true, "call": true, "calls": true, "microsoft": true, "teams": true,
	"zoom": true, "google": true, "meet": true, "webex": true, "slack": true, "huddle": true, "chat": true,
	"the": true, "a": true, "an": true, "and": true, "or": true, "of": true, "for": true, "with": true,
	"to": true, "on": true, "in": true, "at": true, "re": true, "fw": true, "fwd": true,
}

// titleWords are a title's distinct words, lower-cased, without
// punctuation, symbols (emoji) or genericWords.
func titleWords(title string) map[string]bool {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return ' '
	}, title)
	words := map[string]bool{}
	for _, w := range strings.Fields(cleaned) {
		if !genericWords[w] {
			words[w] = true
		}
	}
	return words
}
