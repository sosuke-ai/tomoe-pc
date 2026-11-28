package calendar

import (
	"context"
	"sync"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
)

// eachPlugin runs f for each of plugins at once and waits for them all:
// sources are independent, and one slow one shouldn't hold up the rest.
func (s *Service) eachPlugin(plugins []*pluginSource, f func(*pluginSource)) {
	var wg sync.WaitGroup
	for _, p := range plugins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f(p)
		}()
	}
	wg.Wait()
}

// refetchMiss asks each plug-in that refetches on a miss for day again
// (see pluginSource.RefetchMiss), and reports whether any answered.
func (s *Service) refetchMiss(ctx context.Context, plugins []*pluginSource, day string, started time.Time) bool {
	var mu sync.Mutex
	answered := false
	s.eachPlugin(plugins, func(p *pluginSource) {
		if p.RefetchMiss(ctx, day, started) {
			mu.Lock()
			answered = true
			mu.Unlock()
		}
	})
	return answered
}

// Start prunes the day cache (see Prune) and asks each calendar source
// plug-in for today's events, unless they are cached already; then again
// each time the local day changes, until ctx is done. It returns at once;
// the work happens in the background, and a failure waits for the next
// occasion (a save, the next day). The app and the daemon call it once
// they are up; a CLI command never does.
func (s *Service) Start(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	plugins := s.plugins
	s.mu.Unlock()
	go s.daily(ctx, plugins)
}

// daily is Start's loop. It looks at the date every rollover rather than
// sleeping until midnight, so a machine waking from sleep, or a change of
// time zone, is noticed too.
func (s *Service) daily(ctx context.Context, plugins []*pluginSource) {
	tick := time.NewTicker(s.rollover)
	defer tick.Stop()
	asked := ""
	for {
		if today := s.clock.today(); today != asked {
			asked = today
			s.Prune()
			s.eachPlugin(plugins, func(p *pluginSource) { _, _ = p.Ensure(ctx, today) })
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// SourceDay is one source's events for a day, as `tomoe calendar` shows
// them.
type SourceDay struct {
	Name string
	// Plugin is true for a source plug-in, false for an ICS feed.
	Plugin bool
	// FetchedAt is when a plug-in's day was fetched.
	FetchedAt time.Time
	Events    []calendar.Event
	// Err is why the source couldn't say; Events is then empty.
	Err error
}

// Day is each configured source's events for the local day date
// (YYYY-MM-DD): ICS feeds are read now; plug-ins' days come from the cache,
// asked for first when missing (or always, with refresh). Sources come in
// config order, ICS feeds first.
func (s *Service) Day(ctx context.Context, date string, refresh bool) ([]SourceDay, error) {
	from, to, err := s.clock.bounds(date)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	icals, plugins := s.icals, s.plugins
	s.mu.Unlock()

	out := make([]SourceDay, len(icals)+len(plugins))
	var wg sync.WaitGroup
	for i, p := range icals {
		wg.Add(1)
		go func() {
			defer wg.Done()
			events, err := p.ListEvents(ctx, from, to.Add(-time.Nanosecond))
			out[i] = SourceDay{Name: p.Name(), Events: events, Err: err}
		}()
	}
	for i, p := range plugins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var d *Day
			var err error
			if refresh {
				d, err = p.Refresh(ctx, date)
			} else {
				d, err = p.Ensure(ctx, date)
			}
			sd := SourceDay{Name: p.name, Plugin: true, Err: err}
			if d != nil {
				sd.FetchedAt, sd.Events = d.FetchedAt, d.Events
			}
			out[len(icals)+i] = sd
		}()
	}
	wg.Wait()
	return out, nil
}

// Prune removes cached days older than keep_days (see DayCache.Prune),
// for every source folder, configured or not. A failure is only logged.
func (s *Service) Prune() {
	if s == nil || s.days == nil {
		return
	}
	s.mu.Lock()
	keep := s.keepDays
	s.mu.Unlock()
	removed, err := s.days.Prune(s.clock.today(), keep)
	if err != nil {
		s.logf("calendar: pruning the day cache: %v", err)
	}
	if removed > 0 {
		s.logf("calendar: removed %d cached day(s) older than %d days", removed, keep)
	}
}

// Today is the local date now, YYYY-MM-DD.
func (s *Service) Today() string { return s.clock.today() }

// DayOf is the local date t falls on, YYYY-MM-DD.
func (s *Service) DayOf(t time.Time) string { return s.clock.dayOf(t) }
