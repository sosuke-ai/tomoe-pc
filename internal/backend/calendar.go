package backend

import (
	"github.com/sosuke-ai/tomoe-pc/calendar"
	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// SetCalendar installs a calendar.Enricher for post-save enrichment. External
// projects that embed Tomoe call this before Startup to plug in their own
// resolver — e.g. a directory service or scheduling system — in place of the
// built-in one over config.toml's sources. When called after Startup, the new
// enricher takes effect on the next save.
//
// Passing nil disables calendar enrichment until Startup builds the
// built-in one (before Startup) or for good (after it).
func (a *App) SetCalendar(e calendar.Enricher) {
	a.cal.SetEnricher(e)
}

// SetCalendarParticipantResolver installs an optional post-match hook that
// enriches the participant list on a matched event before it is cached and
// surfaced to the frontend. See calendar.ParticipantResolver for the
// contract.
//
// The resolver runs regardless of which Enricher produced the match; it is
// composable with SetCalendar. Passing nil removes the hook.
func (a *App) SetCalendarParticipantResolver(r calendar.ParticipantResolver) {
	a.cal.SetParticipantResolver(r)
}

// sessionWithCalendar embeds a session and adds the ephemeral calendar_event
// enrichment sourced from the local cache. It is the only place calendar_event
// ever appears in JSON output; session.json on disk is never touched by the
// calendar workstream.
type sessionWithCalendar struct {
	*session.Session
	CalendarEvent *calendar.Event `json:"calendar_event,omitempty"`
}

// withCalendar is sess as the app shows it: titled by
// icalendar.SessionTitle, with the calendar event Tomoe matched it to.
// Only this copy changes; session.json is left as it is.
func (a *App) withCalendar(sess *session.Session) *sessionWithCalendar {
	out := &sessionWithCalendar{Session: sess}
	if sess == nil {
		return out
	}
	sess.Title, out.CalendarEvent = icalendar.SessionTitle(sess, a.store, a.cal.Matches())
	return out
}

// withCalendarSlice is withCalendar for each of sessions.
func (a *App) withCalendarSlice(sessions []*session.Session) []*sessionWithCalendar {
	out := make([]*sessionWithCalendar, len(sessions))
	for i, s := range sessions {
		out[i] = a.withCalendar(s)
	}
	return out
}

// showTitle gives sess the title the app shows it with (see
// icalendar.SessionTitle). Only this copy changes.
func (a *App) showTitle(sess *session.Session) {
	if sess != nil {
		sess.Title, _ = icalendar.SessionTitle(sess, a.store, a.cal.Matches())
	}
}
