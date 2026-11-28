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
// match cache. Nothing it does touches session.json. Safe for concurrent
// use.
type Service struct {
	matches *Store
	log     io.Writer

	mu       sync.Mutex
	enricher calendar.Enricher
	resolver calendar.ParticipantResolver
}

// NewService is a Service keeping its matches in matches (nil keeps none)
// and logging to log (nil discards). It matches nothing until it is given
// an Enricher, by Configure or SetEnricher.
func NewService(matches *Store, log io.Writer) *Service {
	if log == nil {
		log = io.Discard
	}
	return &Service{matches: matches, log: log}
}

// New is the Service config.toml's [calendar] asks for, keeping its
// matches in the default cache.
func New(cfg config.CalendarConfig, log io.Writer) *Service {
	s := NewService(DefaultStore(), log)
	s.Configure(cfg)
	return s
}

// Configure builds the built-in Enricher and participant resolver cfg asks
// for, keeping any already set (an embedder's own wins). Calendar
// enrichment is optional: a problem is logged, never returned, so it can't
// stop Tomoe starting.
func (s *Service) Configure(cfg config.CalendarConfig) {
	if !cfg.Enabled {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.enricher == nil {
		e, err := buildEnricher(cfg, s.log)
		if err != nil {
			s.logf("calendar: enrichment off: %v", err)
		} else {
			s.enricher = e
		}
	}
	if s.resolver == nil {
		r, err := sock.New(cfg.ParticipantResolver)
		switch {
		case err != nil:
			s.logf("calendar: participant resolver off: %v", err)
		case r != nil:
			s.resolver = r
		}
	}
}

// buildEnricher is the built-in Enricher over the sources cfg configures.
func buildEnricher(cfg config.CalendarConfig, log io.Writer) (*DefaultEnricher, error) {
	var providers []Provider
	for _, name := range cfg.Providers {
		switch name {
		case "ical":
			for _, entry := range cfg.ICal {
				p, err := ical.New(entry.Name, entry.URL, nil)
				if err != nil {
					return nil, fmt.Errorf("ical %q: %w", entry.Name, err)
				}
				providers = append(providers, p)
			}
		default:
			// Providers a later release may add (google, outlook): naming
			// one isn't an error, so a config can be written ahead of time.
			_, _ = fmt.Fprintf(log, "calendar: provider %q not yet implemented; skipping\n", name)
		}
	}
	if len(providers) == 0 {
		return nil, fmt.Errorf("no calendar sources configured (add a [[calendar.ical]])")
	}
	enricher, err := NewDefaultEnricher(cfg, providers)
	if err != nil {
		return nil, err
	}
	if cfg.Jev.Enabled {
		adj, err := NewJevAdjudicator(cfg.Jev)
		if err != nil {
			_, _ = fmt.Fprintf(log, "calendar: jev adjudication off: %v\n", err)
		} else if adj != nil {
			enricher.SetJevAdjudicator(adj)
		}
	}
	return enricher, nil
}

// Compile-time check that the ICS provider is a Provider.
var _ Provider = (*ical.Provider)(nil)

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
	s.mu.Unlock()
	if enricher == nil {
		return nil
	}
	cached := &CachedMatch{
		SessionID:   in.SessionID,
		WindowTitle: in.WindowTitle,
		MeetingURL:  in.MeetingURL,
		UpdatedAt:   time.Now(),
	}
	ev, err := enricher.Enrich(ctx, in)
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
		s.logf("calendar: session %s is %q (%s, score %d)", in.SessionID, ev.Title, ev.Provider, ev.MatchScore)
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
