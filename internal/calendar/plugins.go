package calendar

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/calendar/joinurl"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/plugin"
)

// Limits on what Tomoe keeps of a source's answer (docs/calendar.md).
const (
	maxEvents       = 500
	maxParticipants = 500
	// An event starting further than this outside the day asked for is
	// dropped.
	maxOutside = 24 * time.Hour
)

// refetchEvery is how often, at most, a miss makes Tomoe ask one source
// for a day again.
const refetchEvery = time.Hour

// clock is the time and zone a Service works in; tests set their own.
type clock struct {
	now func() time.Time
	loc *time.Location
}

func (c clock) today() string { return c.now().In(c.loc).Format(dateLayout) }

// dayOf is the local day t falls on.
func (c clock) dayOf(t time.Time) string { return t.In(c.loc).Format(dateLayout) }

// bounds is date's start and the next day's, in the local zone.
func (c clock) bounds(date string) (from, to time.Time, err error) {
	d, err := time.ParseInLocation(dateLayout, date, c.loc)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("bad date %q: want YYYY-MM-DD", date)
	}
	return d, d.AddDate(0, 0, 1), nil
}

// pluginSource is one [[calendar.plugin]] entry: a calendar.Source asked
// for a local day at a time, each answer cached in a DayCache. As a
// Provider it only reads the cache; Service decides when to ask.
type pluginSource struct {
	name     string
	src      calendar.Source
	settings map[string]any
	timeout  time.Duration
	refetch  bool
	days     *DayCache
	keepDays int // past days the cache keeps; an older day isn't written
	clock    clock
	// passing is the last day fetched that was too old to cache, kept in
	// memory only so the match it was fetched for can read it.
	passingMu sync.Mutex
	passing   *Day
	zone      string // IANA name of clock.loc, or ""
	log       io.Writer
}

// Name implements Provider.
func (p *pluginSource) Name() string { return p.name }

// ListEvents implements Provider: the cached events starting in [from,
// to], from every day the window touches that is cached. Nothing is asked
// of the source here.
func (p *pluginSource) ListEvents(_ context.Context, from, to time.Time) ([]calendar.Event, error) {
	var out []calendar.Event
	first, err := time.ParseInLocation(dateLayout, p.clock.dayOf(from), p.clock.loc)
	if err != nil {
		return nil, err
	}
	for day := first; !day.After(to) && day.Sub(first) <= 3*24*time.Hour; day = day.AddDate(0, 0, 1) {
		d, err := p.days.Load(p.name, day.Format(dateLayout))
		if err != nil {
			_, _ = fmt.Fprintf(p.log, "calendar %s: %v\n", p.name, err)
			continue
		}
		if d == nil {
			d = p.passingDay(day.Format(dateLayout))
		}
		if d == nil {
			continue
		}
		for _, ev := range d.Events {
			if !ev.StartTime.Before(from) && !ev.StartTime.After(to) {
				out = append(out, ev)
			}
		}
	}
	return out, nil
}

// current reports whether d holds date's events as they were on that day:
// fetched once it had begun. A day fetched before it began (the evening
// before, near midnight) is asked for again.
func current(d *Day, from time.Time) bool {
	return d != nil && !d.FetchedAt.Before(from)
}

// Ensure returns date's cached events, asking the source for them first
// when they aren't cached or were fetched before the day began. A failure
// is logged and returned; nothing is cached then, so the day is asked for
// again on the next occasion (never in a loop).
func (p *pluginSource) Ensure(ctx context.Context, date string) (*Day, error) {
	from, _, err := p.clock.bounds(date)
	if err != nil {
		return nil, err
	}
	if d, err := p.days.Load(p.name, date); err == nil && current(d, from) {
		return d, nil
	}
	if d := p.passingDay(date); d != nil {
		return d, nil // too old to cache, fetched for this run already
	}
	return p.fetch(ctx, date, func(d *Day) bool { return current(d, from) })
}

// Refresh asks the source for date again, whatever is cached.
func (p *pluginSource) Refresh(ctx context.Context, date string) (*Day, error) {
	return p.fetch(ctx, date, nil)
}

// RefetchMiss asks the source for date again after a recording that
// started at started matched nothing, when the day was fetched before the
// recording started (so a meeting added since could be missing) and the
// source hasn't been asked again because of a miss in the last hour. It
// reports whether it asked and got an answer.
func (p *pluginSource) RefetchMiss(ctx context.Context, date string, started time.Time) bool {
	if !p.refetch {
		return false
	}
	d, err := p.days.Load(p.name, date)
	if err != nil || d == nil || !d.FetchedAt.Before(started) {
		return false
	}
	unlock, err := p.days.Lock(ctx, p.name)
	if err != nil {
		_, _ = fmt.Fprintf(p.log, "calendar %s: %v\n", p.name, err)
		return false
	}
	now := p.clock.now()
	last := p.days.LastRefetch(p.name)
	if !last.IsZero() && now.Sub(last) < refetchEvery {
		unlock()
		return false
	}
	if err := p.days.NoteRefetch(p.name, now); err != nil {
		_, _ = fmt.Fprintf(p.log, "calendar %s: %v\n", p.name, err)
	}
	unlock()
	_, _ = fmt.Fprintf(p.log, "calendar %s: a recording from %s matched nothing; asking for %s again\n", p.name, started.In(p.clock.loc).Format("15:04"), date)
	_, err = p.fetch(ctx, date, nil)
	return err == nil
}

// fetch asks the source for date and caches its answer, holding the
// source's lock. skip, when given, is checked under the lock first: what
// another process (or goroutine) cached while this one waited for the lock
// is used as it is.
func (p *pluginSource) fetch(ctx context.Context, date string, skip func(*Day) bool) (*Day, error) {
	from, to, err := p.clock.bounds(date)
	if err != nil {
		return nil, err
	}
	unlock, err := p.days.Lock(ctx, p.name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if skip != nil {
		if d, err := p.days.Load(p.name, date); err == nil && skip(d) {
			return d, nil
		}
	}

	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	began := p.clock.now()
	events, err := p.src.Events(ctx, calendar.Request{
		Version:  calendar.Version,
		Action:   calendar.ActionEvents,
		Source:   p.name,
		Settings: p.settings,
		Date:     date,
		TimeZone: p.zone,
		From:     from,
		To:       to,
		// Whole seconds, as configured; never 0.
		TimeoutSeconds: max(int(p.timeout/time.Second), 1),
	})
	if err != nil {
		_, _ = fmt.Fprintf(p.log, "calendar %s: asking for %s failed: %v\n", p.name, date, err)
		return nil, err
	}
	d := &Day{
		Source:    p.name,
		Date:      date,
		TimeZone:  p.zone,
		From:      from,
		To:        to,
		FetchedAt: began,
		Events:    p.clean(events, from, to),
	}
	if p.tooOld(date) {
		// Used for this match or listing, never kept on disk: the cache
		// holds keep_days past days at most.
		p.passingMu.Lock()
		p.passing = d
		p.passingMu.Unlock()
		_, _ = fmt.Fprintf(p.log, "calendar %s: %d event(s) on %s (older than keep_days: not cached)\n", p.name, len(d.Events), date)
		return d, nil
	}
	if err := p.days.Save(d); err != nil {
		_, _ = fmt.Fprintf(p.log, "calendar %s: %v\n", p.name, err)
		return nil, err
	}
	_, _ = fmt.Fprintf(p.log, "calendar %s: %d event(s) on %s\n", p.name, len(d.Events), date)
	return d, nil
}

// passingDay is the too-old day fetched last if it is date's, else nil.
func (p *pluginSource) passingDay(date string) *Day {
	p.passingMu.Lock()
	defer p.passingMu.Unlock()
	if p.passing != nil && p.passing.Date == date {
		return p.passing
	}
	return nil
}

// tooOld reports whether date is older than the cache keeps (see
// DayCache.Prune).
func (p *pluginSource) tooOld(date string) bool {
	keep := p.keepDays
	if keep < 1 {
		keep = config.DefaultKeepDays
	}
	today, err := time.ParseInLocation(dateLayout, p.clock.today(), p.clock.loc)
	if err != nil {
		return false
	}
	return date < today.AddDate(0, 0, -keep).Format(dateLayout)
}

// clean applies the protocol's rules to a source's events: each needs a
// title and its times, and is kept only if it starts within a day of [from,
// to); at most maxEvents are kept (the earliest), each with at most
// maxParticipants participants (participant_count keeps the true number).
// Statuses are normalized, and each event is marked as this source's.
func (p *pluginSource) clean(events []calendar.Event, from, to time.Time) []calendar.Event {
	out := make([]calendar.Event, 0, len(events))
	dropped := 0
	for _, ev := range events {
		ev.Title = strings.TrimSpace(ev.Title)
		if ev.Title == "" || ev.StartTime.IsZero() || ev.EndTime.IsZero() || ev.EndTime.Before(ev.StartTime) ||
			ev.StartTime.Before(from.Add(-maxOutside)) || !ev.StartTime.Before(to.Add(maxOutside)) {
			dropped++
			continue
		}
		ev.Source = "plugin"
		ev.Provider = p.name
		ev.MatchedAt = time.Time{}
		ev.MatchScore = 0
		ev.Status = normalizeStatus(ev.Status)
		ev.MyResponse = normalizeResponse(ev.MyResponse)
		ev.MatchReason = ""
		if ev.MeetingURL == "" {
			ev.MeetingURL = joinurl.Find(ev.Title)
		}
		if ev.ParticipantCount < len(ev.Participants) {
			ev.ParticipantCount = len(ev.Participants)
		}
		if len(ev.Participants) > maxParticipants {
			ev.Participants = ev.Participants[:maxParticipants]
		}
		out = append(out, ev)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartTime.Before(out[j].StartTime) })
	if len(out) > maxEvents {
		dropped += len(out) - maxEvents
		out = out[:maxEvents]
	}
	if dropped > 0 {
		_, _ = fmt.Fprintf(p.log, "calendar %s: left out %d event(s): no title or times, outside the day, or past %d\n", p.name, dropped, maxEvents)
	}
	return out
}

// normalizeStatus is an event status as the protocol spells it.
func normalizeStatus(s string) string {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "canceled":
		return calendar.StatusCancelled
	default:
		return s
	}
}

// normalizeResponse is an answer to an invite as the protocol spells it.
func normalizeResponse(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "needsaction", "needs-action", "needs_action":
		return calendar.ResponseNeedsAction
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

// buildPluginSources makes a source for each [[calendar.plugin]] entry. A
// bad entry (a bad or repeated name, a plug-in that isn't installed, a
// value whose ${VAR} or $(command) couldn't be expanded) is logged and left
// out; the rest still work.
func buildPluginSources(entries []config.CalendarPluginConfig, days *DayCache, clk clock, keepDays int, log io.Writer) []*pluginSource {
	var out []*pluginSource
	seen := map[string]bool{}
	zone := zoneName(clk.loc)
	for i, e := range entries {
		if !ValidSourceName(e.Name) {
			_, _ = fmt.Fprintf(log, "calendar: [[calendar.plugin]] entry %d left out: name %q must be letters, digits, '-' or '_'\n", i+1, e.Name)
			continue
		}
		if seen[e.Name] {
			_, _ = fmt.Fprintf(log, "calendar: [[calendar.plugin]] %q is configured twice; using the first\n", e.Name)
			continue
		}
		seen[e.Name] = true
		kind := e.Kind
		if kind == "" {
			kind = KindCommand
		}
		command := e.Command
		if kind == KindCommand && strings.TrimSpace(command) == "" {
			path, err := plugin.Find(PluginExecutable(e.Name))
			if err != nil {
				_, _ = fmt.Fprintf(log, "calendar: [[calendar.plugin]] %q left out: %v\n", e.Name, err)
				continue
			}
			command = path
		}
		if err := e.Unresolved(); err != nil {
			_, _ = fmt.Fprintf(log, "calendar: [[calendar.plugin]] %q left out: couldn't expand %v\n", e.Name, err)
			continue
		}
		settings, err := e.ExpandedSettings()
		if err != nil {
			_, _ = fmt.Fprintf(log, "calendar: [[calendar.plugin]] %q left out: couldn't expand %v\n", e.Name, err)
			continue
		}
		timeout := time.Duration(e.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = DefaultPluginTimeout
		}
		src, err := calendar.NewSource(kind, calendar.SourceConfig{
			Name:     e.Name,
			Command:  command,
			Timeout:  timeout,
			Settings: settings,
			Log:      log,
		})
		if err != nil {
			_, _ = fmt.Fprintf(log, "calendar: [[calendar.plugin]] %q left out: %v\n", e.Name, err)
			continue
		}
		out = append(out, &pluginSource{
			name:     e.Name,
			src:      src,
			settings: settings,
			timeout:  timeout,
			refetch:  e.Refetches(),
			days:     days,
			keepDays: keepDays,
			clock:    clk,
			zone:     zone,
			log:      log,
		})
	}
	return out
}

// PluginExecutable is the executable a [[calendar.plugin]] entry with no
// command runs.
func PluginExecutable(name string) string { return "tomoe-calendar-" + name }

// LocalZone is the machine's IANA time zone ("America/Toronto"), or ""
// when it can't be told.
func LocalZone() string { return zoneName(time.Local) }

// zoneName is loc's IANA name ("America/Toronto"), or "" when it can't be
// told: time.Local calls itself "Local", so its name comes from TZ or the
// /etc/localtime link.
func zoneName(loc *time.Location) string {
	if loc != time.Local {
		if name := loc.String(); name != "Local" {
			return name
		}
		return ""
	}
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); tz != "" {
		if _, err := time.LoadLocation(tz); err == nil && !filepath.IsAbs(tz) {
			return tz
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(target, "zoneinfo/"); ok {
			if _, err := time.LoadLocation(name); err == nil {
				return name
			}
		}
	}
	if data, err := os.ReadFile("/etc/timezone"); err == nil {
		if name := strings.TrimSpace(string(data)); name != "" {
			if _, err := time.LoadLocation(name); err == nil {
				return name
			}
		}
	}
	return ""
}
