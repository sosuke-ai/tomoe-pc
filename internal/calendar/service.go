package calendar

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/calendar/ical"
	"github.com/sosuke-ai/tomoe-pc/internal/calendar/joinurl"
	"github.com/sosuke-ai/tomoe-pc/internal/calendar/sock"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// Service links saved meetings to calendar events, for the app and the
// daemon alike. It runs the Enricher (the built-in one over the configured
// sources, or an embedder's own) for a session, lets the optional
// ParticipantResolver amend the match, and keeps the result in the local
// match cache. For calendar source plug-ins it also decides when each is
// asked for a day: daily (Start), when a saved meeting's day isn't cached,
// and again after a miss. Nothing it does touches session.json. Safe for
// concurrent use.
type Service struct {
	matches *Store
	days    *DayCache
	log     io.Writer
	clock   clock
	// rollover is how often Start checks whether the local day changed.
	rollover time.Duration
	// keepDays is how many past days the day cache keeps (see Prune).
	keepDays int

	mu       sync.Mutex
	enricher calendar.Enricher
	resolver calendar.ParticipantResolver
	// builtin is the enricher Configure built (nil if none). Only while
	// it is the one in use are the plug-in sources asked for days at
	// match time: an embedder's own enricher has its own sources.
	builtin *DefaultEnricher
	icals   []Provider
	plugins []*pluginSource
}

// NewService is a Service keeping its matches in matches (nil keeps none)
// and logging to log (nil discards). It matches nothing until it is given
// an Enricher, by Configure or SetEnricher.
func NewService(matches *Store, log io.Writer) *Service {
	if log == nil {
		log = io.Discard
	}
	return &Service{
		matches:  matches,
		days:     NewDayCache(DefaultDayCacheDir()),
		log:      log,
		clock:    clock{now: time.Now, loc: time.Local},
		rollover: time.Minute,
		keepDays: config.DefaultKeepDays,
	}
}

// New is the Service config.toml's [calendar] asks for, keeping its
// matches and days in the default caches.
func New(cfg config.CalendarConfig, log io.Writer) *Service {
	s := NewService(DefaultStore(), log)
	s.Configure(cfg)
	return s
}

// Configure builds the built-in Enricher over the sources cfg configures
// and the participant resolver it asks for, keeping any already set (an
// embedder's own wins). Calendar enrichment is optional: a problem is
// logged, never returned, so it can't stop Tomoe starting.
func (s *Service) Configure(cfg config.CalendarConfig) {
	if !cfg.Enabled {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keepDays = cfg.KeepDays
	if s.keepDays < 1 || s.keepDays > 365 {
		s.logf("calendar: keep_days = %d is out of range (1-365); keeping %d days", cfg.KeepDays, config.DefaultKeepDays)
		s.keepDays = config.DefaultKeepDays
	}
	if s.builtin == nil {
		s.icals, s.plugins = buildSources(cfg, s.days, s.clock, s.keepDays, s.log)
		providers := append([]Provider(nil), s.icals...)
		for _, p := range s.plugins {
			providers = append(providers, p)
		}
		if len(providers) == 0 {
			s.logf("calendar: enrichment off: no calendar sources configured (add a [[calendar.ical]] or a [[calendar.plugin]])")
		} else if e, err := buildEnricher(cfg, providers, s.log); err != nil {
			s.logf("calendar: enrichment off: %v", err)
		} else {
			s.builtin = e
			if s.enricher == nil {
				s.enricher = e
			}
		}
	}
	if s.resolver == nil {
		r, err := sock.New(cfg.ParticipantResolver)
		switch {
		case cfg.ParticipantResolver.Enabled && cfg.ParticipantResolver.Unresolved() != nil:
			s.logf("calendar: participant resolver off: couldn't expand %v", cfg.ParticipantResolver.Unresolved())
		case err != nil:
			s.logf("calendar: participant resolver off: %v", err)
		case r != nil:
			s.resolver = r
		}
	}
}

// buildSources makes the sources cfg configures: its ICS feeds and its
// source plug-ins. A bad entry is logged and left out.
func buildSources(cfg config.CalendarConfig, days *DayCache, clk clock, keepDays int, log io.Writer) (icals []Provider, plugins []*pluginSource) {
	for _, name := range cfg.Sources() {
		switch name {
		case "ical":
			for _, entry := range cfg.ICal {
				if err := entry.Unresolved(); err != nil {
					_, _ = fmt.Fprintf(log, "calendar: [[calendar.ical]] %q left out: couldn't expand %v\n", entry.Name, err)
					continue
				}
				p, err := ical.New(entry.Name, entry.URL, nil)
				if err != nil {
					_, _ = fmt.Fprintf(log, "calendar: [[calendar.ical]] %q left out: %v\n", entry.Name, err)
					continue
				}
				p.SetMyEmails(cfg.MyEmails)
				icals = append(icals, p)
			}
		case "plugin":
			plugins = buildPluginSources(cfg.Plugins, days, clk, keepDays, log)
		default:
			// Providers a later release may add (google, outlook): naming
			// one isn't an error, so a config can be written ahead of time.
			_, _ = fmt.Fprintf(log, "calendar: provider %q not yet implemented; skipping\n", name)
		}
	}
	return icals, plugins
}

// buildEnricher is the built-in Enricher over providers.
func buildEnricher(cfg config.CalendarConfig, providers []Provider, log io.Writer) (*DefaultEnricher, error) {
	enricher, err := NewDefaultEnricher(cfg, providers)
	if err != nil {
		return nil, err
	}
	if cfg.Jev.Enabled && cfg.Jev.Unresolved() != nil {
		_, _ = fmt.Fprintf(log, "calendar: jev adjudication off: couldn't expand %v\n", cfg.Jev.Unresolved())
	} else if cfg.Jev.Enabled {
		adj, err := NewJevAdjudicator(cfg.Jev)
		if err != nil {
			_, _ = fmt.Fprintf(log, "calendar: jev adjudication off: %v\n", err)
		} else if adj != nil {
			enricher.SetJevAdjudicator(adj)
		}
	}
	return enricher, nil
}

// Compile-time checks that the sources are Providers.
var (
	_ Provider = (*ical.Provider)(nil)
	_ Provider = (*pluginSource)(nil)
)

// SetEnricher replaces the Enricher; nil turns matching off.
func (s *Service) SetEnricher(e calendar.Enricher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enricher = e
}

// SetParticipantResolver replaces the participant resolver; nil removes it.
func (s *Service) SetParticipantResolver(r calendar.ParticipantResolver) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resolver = r
}

// Enabled reports whether the Service matches sessions at all.
func (s *Service) Enabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enricher != nil
}

// Matches is the match cache, or nil.
func (s *Service) Matches() *Store {
	if s == nil {
		return nil
	}
	return s.matches
}

// Input is what an Enricher is told about sess. windowTitle is the meeting
// window's title when the meeting detector started the recording, "" when
// unknown; a join URL in it is passed on.
func Input(sess *session.Session, windowTitle string) calendar.MatchInput {
	return calendar.MatchInput{
		SessionID:   sess.ID,
		StartTime:   sess.CreatedAt,
		EndTime:     sess.EndedAt,
		Platform:    sess.Platform,
		MeetingURL:  joinurl.Find(windowTitle),
		WindowTitle: windowTitle,
		Transcript:  flattenTranscript(sess),
	}
}

// Match matches in to a calendar event and caches the outcome, a match
// or none, under in.SessionID. It returns the event, or nil. It never
// fails: problems are logged, and a session without a match is simply
// shown as recorded.
func (s *Service) Match(ctx context.Context, in calendar.MatchInput) *calendar.Event {
	if s == nil || in.SessionID == "" {
		return nil
	}
	s.mu.Lock()
	enricher, resolver := s.enricher, s.resolver
	var plugins []*pluginSource
	if enricher != nil && enricher == calendar.Enricher(s.builtin) {
		plugins = s.plugins
	}
	s.mu.Unlock()
	if enricher == nil {
		return nil
	}
	// The meeting's day from each plug-in, asked for first if it isn't
	// cached (a past recording, or the machine was off at the day's
	// start). A failure only means that source can't match.
	day := s.clock.dayOf(in.StartTime)
	if !in.StartTime.IsZero() {
		s.eachPlugin(plugins, func(p *pluginSource) { _, _ = p.Ensure(ctx, day) })
	}
	cached := &CachedMatch{
		SessionID:   in.SessionID,
		WindowTitle: in.WindowTitle,
		MeetingURL:  in.MeetingURL,
		UpdatedAt:   time.Now(),
	}
	ev, err := enricher.Enrich(ctx, in)
	if err == nil && ev == nil && !in.StartTime.IsZero() && s.refetchMiss(ctx, plugins, day, in.StartTime) {
		// A meeting added to the calendar after the day was fetched.
		ev, err = enricher.Enrich(ctx, in)
	}
	if err != nil {
		s.logf("calendar: matching session %s: %v", in.SessionID, err)
	} else if ev != nil {
		// Optional post-match participant enrichment: on failure the
		// event keeps whatever the enricher produced.
		if resolver != nil {
			if rerr := resolver.ResolveParticipants(ctx, ev); rerr != nil {
				s.logf("calendar: participant resolver for session %s: %v", in.SessionID, rerr)
			}
		}
		cached.CalendarEvent = ev
		s.logf("calendar: session %s is %q (%s; %s, score %d)", in.SessionID, ev.Title, ev.Provider, ev.MatchReason, ev.MatchScore)
	}
	if s.matches != nil {
		if err := s.matches.Save(cached); err != nil {
			s.logf("calendar: caching the match for session %s: %v", in.SessionID, err)
		}
	}
	return cached.CalendarEvent
}

// MatchSession matches sess (see Input and Match).
func (s *Service) MatchSession(ctx context.Context, sess *session.Session, windowTitle string) *calendar.Event {
	if sess == nil {
		return nil
	}
	return s.Match(ctx, Input(sess, windowTitle))
}

// MatchLater matches sess in the background, so a slow calendar source
// doesn't hold up the rest of a save. What the match needs is read from
// sess before MatchLater returns, so sess may change afterwards. wait
// returns once the match is cached.
func (s *Service) MatchLater(ctx context.Context, sess *session.Session, windowTitle string) (wait func()) {
	if !s.Enabled() || sess == nil {
		return func() {}
	}
	in := Input(sess, windowTitle)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Match(ctx, in)
	}()
	return func() { <-done }
}

// Rematch matches sess again unless it already has a match: after a
// re-transcription, whose new text may settle a match the old one
// couldn't. A match made before is kept, so re-transcribing never unlinks
// an event the user relies on. The window title recorded with the first
// attempt is reused.
func (s *Service) Rematch(ctx context.Context, sess *session.Session) {
	if !s.Enabled() || sess == nil {
		return
	}
	windowTitle := ""
	if s.matches != nil {
		existing, err := s.matches.Load(sess.ID)
		if err != nil {
			s.logf("calendar: %v", err)
		}
		if existing != nil {
			if existing.CalendarEvent != nil {
				return
			}
			windowTitle = existing.WindowTitle
		}
	}
	s.MatchSession(ctx, sess, windowTitle)
}

// MatchAgain matches sess again even if it has a match, with the window
// title recorded with its first attempt: for `tomoe calendar --refresh`,
// after the calendar was asked again.
func (s *Service) MatchAgain(ctx context.Context, sess *session.Session) *calendar.Event {
	if !s.Enabled() || sess == nil {
		return nil
	}
	windowTitle := ""
	if s.matches != nil {
		if existing, err := s.matches.Load(sess.ID); err == nil && existing != nil {
			windowTitle = existing.WindowTitle
		}
	}
	return s.MatchSession(ctx, sess, windowTitle)
}

// Matched is the calendar event session id was matched to, or nil.
func (s *Service) Matched(id string) *calendar.Event {
	if s == nil || s.matches == nil || id == "" {
		return nil
	}
	m, err := s.matches.Load(id)
	if err != nil {
		s.logf("calendar: %v", err)
		return nil
	}
	if m == nil {
		return nil
	}
	return m.CalendarEvent
}

// Forget drops what is cached for session id, when the session is deleted:
// attendee names and addresses aren't kept for a meeting that is gone.
func (s *Service) Forget(id string) {
	if s == nil || s.matches == nil || id == "" {
		return
	}
	if err := s.matches.Delete(id); err != nil {
		s.logf("calendar: %v", err)
	}
}

func (s *Service) logf(format string, args ...any) {
	_, _ = fmt.Fprintf(s.log, format+"\n", args...)
}

// flattenTranscript renders a session's segments as a single plain-text
// string, in order, for adjudicators that decide on topic content.
// Speakers are prefixed so an LLM sees the turn boundaries.
func flattenTranscript(sess *session.Session) string {
	if sess == nil || len(sess.Segments) == 0 {
		return ""
	}
	var b strings.Builder
	for _, seg := range sess.Segments {
		if seg.Status == session.StatusRemoved {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		if seg.Speaker != "" {
			b.WriteString(seg.Speaker)
			b.WriteString(": ")
		}
		b.WriteString(seg.Text)
	}
	return b.String()
}
