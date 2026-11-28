package calendar

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
)

// DefaultEnricher is Tomoe's built-in calendar.Enricher. It composes one or
// more Providers, lists events in an asymmetric window around the session
// start, scores each, and returns the top match above the configured
// threshold (or nil).
//
// Safe for concurrent Enrich calls; each call may fan out to Providers in
// parallel.
type DefaultEnricher struct {
	providers []Provider
	scoring   scoringConfig
	cache     *providerCache
	jev       *JevAdjudicator // optional; nil disables adjudication
}

// SetJevAdjudicator installs an optional Jev-based topic adjudicator. The
// adjudicator is invoked only when the heuristic score alone is ambiguous
// (see Enrich). Passing nil disables it.
func (e *DefaultEnricher) SetJevAdjudicator(j *JevAdjudicator) {
	if e == nil {
		return
	}
	e.jev = j
}

// NewDefaultEnricher constructs a DefaultEnricher from a CalendarConfig plus
// concrete Providers. Callers wire providers based on cfg.Providers (e.g.
// "ical" → ical.New(...) — done by the backend, not here, to keep this
// package's dependencies bounded).
func NewDefaultEnricher(cfg config.CalendarConfig, providers []Provider) (*DefaultEnricher, error) {
	if len(providers) == 0 {
		return nil, errors.New("calendar: no providers configured")
	}
	startWindow := time.Duration(cfg.MatchStartWindowMinutes) * time.Minute
	if startWindow <= 0 {
		startWindow = 15 * time.Minute
	}
	ttl := time.Duration(cfg.CacheTTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	threshold := cfg.MatchScoreThreshold
	if threshold <= 0 {
		threshold = 40
	}
	return &DefaultEnricher{
		providers: providers,
		scoring: scoringConfig{
			startWindow:    startWindow,
			endBounded:     cfg.MatchEndWindowBound,
			scoreThreshold: threshold,
		},
		cache: newProviderCache(ttl),
	}, nil
}

// Enrich implements calendar.Enricher.
//
// Flow:
//  1. List events from every provider in parallel, over a window around the
//     session start that also takes in meetings already under way.
//  2. Keep the plausible candidates (see listAndScore), the same event from
//     two sources once, and score them (start alignment + URL + platform).
//  3. A lone candidate matches whatever its score: it is the only event at
//     that time, and most recordings are started by hand, which tells the
//     matcher nothing but the time.
//  4. Of several, the top one matches only when it clears the threshold
//     and leads the next by matchMargin. Otherwise a Jev adjudicator, if
//     installed, is asked about the candidates' topics and the rule is
//     applied again; without one there is no match. Overlapping events are
//     never picked between arbitrarily.
func (e *DefaultEnricher) Enrich(ctx context.Context, in calendar.MatchInput) (*calendar.Event, error) {
	if e == nil || len(e.providers) == 0 {
		return nil, nil
	}
	if in.StartTime.IsZero() {
		return nil, nil
	}

	from, to := candidateWindow(in.StartTime, e.scoring.startWindow, e.scoring.endBounded)

	scored := e.listAndScore(ctx, in, from, to)
	// Stronger evidence than time wins: when the meeting window names
	// events (by join URL or title), only those are weighed.
	if named := withEvidence(scored); len(named) > 0 {
		scored = named
	}
	switch len(scored) {
	case 0:
		return nil, nil
	case 1:
		reason := ReasonOnlyEvent
		if scored[0].evidence != "" {
			reason = scored[0].evidence
		}
		return matched(scored[0], reason), nil
	}
	if best := decide(scored, e.scoring.scoreThreshold); best != nil {
		return matched(*best, fmt.Sprintf("highest score, %d ahead of the next", best.lead)), nil
	}
	// Jev topic adjudication: only when the heuristic alone can't decide.
	if e.jev == nil || in.Transcript == "" {
		return nil, nil
	}
	e.applyJev(ctx, in.Transcript, scored)
	if best := decide(scored, e.scoring.scoreThreshold); best != nil {
		return matched(*best, fmt.Sprintf("highest score with the topic check, %d ahead of the next", best.lead)), nil
	}
	return nil, nil
}

// MatchReasons of a match that was the only candidate: on time alone, or
// named by the meeting window (see withEvidence).
const (
	ReasonOnlyEvent   = "only event at that time"
	ReasonJoinURL     = "the meeting window has its join link"
	ReasonWindowTitle = "the meeting window is titled for it"
)

// withEvidence are the candidates the meeting window names, by join URL
// or title.
func withEvidence(scored []scoredEvent) []scoredEvent {
	var out []scoredEvent
	for _, c := range scored {
		if c.evidence != "" {
			out = append(out, c)
		}
	}
	return out
}

// matched is the Event a winning candidate becomes.
func matched(best scoredEvent, reason string) *calendar.Event {
	out := best.event
	out.Provider = best.provider
	out.MatchedAt = time.Now()
	out.MatchScore = best.total
	out.MatchReason = reason
	return &out
}

// applyJev asks the adjudicator about every candidate that could plausibly
// become the winner. Errors are logged and the candidate keeps its
// heuristic-only score.
//
// When two or more candidates each receive a confident "yes" (typical for
// back-to-back meetings that overlap in the calendar), a second Jev call
// tie-breaks between them so we only credit the one the user actually
// attended.
func (e *DefaultEnricher) applyJev(ctx context.Context, transcript string, scored []scoredEvent) {
	// Track which scored entries earned a "yes" boost, so a tie-break can
	// choose among them (or reject them all).
	var yesIdx []int
	for i := range scored {
		bonus, choice, err := e.jev.Score(ctx, transcript, scored[i].event)
		if err != nil {
			log.Printf("calendar: jev adjudication failed for %q: %v", scored[i].event.Title, err)
			continue
		}
		scored[i].total += bonus
		if scored[i].total > 100 {
			scored[i].total = 100
		}
		if choice == choiceYes {
			yesIdx = append(yesIdx, i)
		}
	}
	if len(yesIdx) < 2 {
		return
	}
	e.tieBreakYesWinners(ctx, transcript, scored, yesIdx)
}

// tieBreakYesWinners asks Jev, in a single call, which of the yes-boosted
// candidates the transcript is actually about. Losers have their yes-boost
// cleared so decide picks the true winner. If Jev says "none", ALL
// yes-boosts are cleared and the matcher falls back to heuristic-only
// scoring (typically leaving no candidate above threshold, i.e. no match).
func (e *DefaultEnricher) tieBreakYesWinners(ctx context.Context, transcript string, scored []scoredEvent, yesIdx []int) {
	events := make([]calendar.Event, len(yesIdx))
	for i, idx := range yesIdx {
		events[i] = scored[idx].event
	}
	outcome, err := e.jev.TieBreak(ctx, transcript, events)
	if err != nil {
		log.Printf("calendar: jev tie-break failed: %v", err)
		return
	}
	switch outcome {
	case TieBreakUndecided:
		// Below margin — leave every yes-boost in place; they cancel out,
		// so decide finds no clear winner unless the heuristic had one.
		return
	case TieBreakNone:
		// Jev is confident none of them matches — drop every yes-boost.
		for _, idx := range yesIdx {
			scored[idx].total -= e.jev.weight
			if scored[idx].total < 0 {
				scored[idx].total = 0
			}
		}
		return
	default:
		if outcome < 0 || outcome >= len(yesIdx) {
			return
		}
		// Clear the yes-boost from every yes-winner EXCEPT the picked one.
		keep := yesIdx[outcome]
		for _, idx := range yesIdx {
			if idx == keep {
				continue
			}
			scored[idx].total -= e.jev.weight
			if scored[idx].total < 0 {
				scored[idx].total = 0
			}
		}
	}
}

// listAndScore fans out to every Provider in parallel, keeps the
// candidates and scores them. Provider errors are logged and skipped so a
// broken feed doesn't fail the whole enrichment.
//
// A candidate is a meeting-like event (one with a join URL, a platform or
// at least two people: a subscribed calendar's pool schedule or focus
// block is not) that is neither cancelled, all-day nor declined by the
// calendar's owner, and that the recording overlaps enough: the overlap
// covers half the event or half the recording. (Matching runs once the
// recording has ended; one with no end yet falls back to its start: the
// event starts within the start window of it, or was under way.) Events
// that aren't candidates never match and never stand in another's way.
// Stronger evidence than time makes a candidate of any event the
// recording overlaps at all: its join URL in the meeting window's title
// (even one the owner declined), or a strong likeness between that title
// and the event's. The same event from two sources (same event_id, or
// same title and start) is kept once, at its higher score.
func (e *DefaultEnricher) listAndScore(ctx context.Context, in calendar.MatchInput, from, to time.Time) []scoredEvent {
	type providerResult struct {
		provider string
		events   []calendar.Event
	}
	results := make([]providerResult, len(e.providers))

	var wg sync.WaitGroup
	for i, p := range e.providers {
		wg.Add(1)
		go func(i int, p Provider) {
			defer wg.Done()
			events, err := e.listWithCache(ctx, p, from, to)
			if err != nil {
				log.Printf("calendar: provider %q failed: %v", p.Name(), err)
				return
			}
			results[i] = providerResult{provider: p.Name(), events: events}
		}(i, p)
	}
	wg.Wait()

	var scored []scoredEvent
	for _, r := range results {
		for _, ev := range r.events {
			ok, evidence := e.candidate(ev, in)
			if !ok {
				continue
			}
			c := scoredEvent{event: ev, total: score(ev, in, e.scoring), provider: r.provider, evidence: evidence}
			if i := sameEvent(scored, ev); i >= 0 {
				if c.evidence == "" {
					c.evidence = scored[i].evidence
				}
				if c.total > scored[i].total {
					scored[i] = c
				} else {
					scored[i].evidence = c.evidence
				}
				continue
			}
			scored = append(scored, c)
		}
	}
	return scored
}

// candidate reports whether ev could be the meeting in records (see
// listAndScore), and, when the meeting window names it, how
// (ReasonJoinURL, ReasonWindowTitle).
func (e *DefaultEnricher) candidate(ev calendar.Event, in calendar.MatchInput) (ok bool, evidence string) {
	if !ev.Matchable() {
		return false, "" // cancelled or all-day: never what was recorded
	}
	ov := overlapOf(ev, in)
	switch {
	case scoreURL(ev, in.MeetingURL) > 0:
		evidence = ReasonJoinURL
	case meetingLike(ev) && ev.MyResponse != calendar.ResponseDeclined && scoreTitle(ev, in.WindowTitle) >= strongTitle:
		evidence = ReasonWindowTitle
	}
	if evidence != "" {
		if ov.known {
			return ov.overlap > 0, evidence
		}
		return startPlausible(ev, in.StartTime, e.scoring.startWindow), evidence
	}
	if ev.MyResponse == calendar.ResponseDeclined || !meetingLike(ev) {
		return false, ""
	}
	if ov.known {
		return ov.coverage >= minOverlap || ov.share >= minOverlap, ""
	}
	return startPlausible(ev, in.StartTime, e.scoring.startWindow), ""
}

// minOverlap is how much of the event, or of the recording, their overlap
// must cover for the event to be a candidate on time alone.
const minOverlap = 0.5

// meetingLike reports whether ev looks like a meeting rather than a
// calendar entry nobody joins (a subscribed calendar's schedule, a focus
// block): it has a join URL, a platform, or at least two people.
func meetingLike(ev calendar.Event) bool {
	return ev.MeetingURL != "" || ev.Platform != "" || max(ev.ParticipantCount, len(ev.Participants)) >= 2
}

// startPlausible is the candidate rule for a recording with no end yet:
// ev starts within window of start, or start falls inside it.
func startPlausible(ev calendar.Event, start time.Time, window time.Duration) bool {
	lag := start.Sub(ev.StartTime)
	if lag < 0 {
		lag = -lag
	}
	if lag <= window {
		return true
	}
	return !start.Before(ev.StartTime) && start.Before(ev.EndTime)
}

// sameEvent is the index in scored of ev from another source, or -1.
func sameEvent(scored []scoredEvent, ev calendar.Event) int {
	for i, c := range scored {
		if ev.EventID != "" && c.event.EventID == ev.EventID {
			return i
		}
		if c.event.StartTime.Equal(ev.StartTime) && strings.EqualFold(oneLine(c.event.Title), oneLine(ev.Title)) {
			return i
		}
	}
	return -1
}

func (e *DefaultEnricher) listWithCache(ctx context.Context, p Provider, from, to time.Time) ([]calendar.Event, error) {
	if _, local := p.(*pluginSource); local {
		// Already a local cache, and a refetch after a miss must be
		// seen by the very next Enrich.
		return p.ListEvents(ctx, from, to)
	}
	if cached, ok := e.cache.get(p.Name(), from, to); ok {
		return cached, nil
	}
	events, err := p.ListEvents(ctx, from, to)
	if err != nil {
		return nil, err
	}
	e.cache.set(p.Name(), from, to, events)
	return events, nil
}

// Ensure DefaultEnricher satisfies the public interface at compile time.
var _ calendar.Enricher = (*DefaultEnricher)(nil)

// ProviderList is a convenience returning provider names — useful when
// logging the current configuration.
func (e *DefaultEnricher) ProviderList() []string {
	if e == nil {
		return nil
	}
	names := make([]string, len(e.providers))
	for i, p := range e.providers {
		names[i] = p.Name()
	}
	return names
}
