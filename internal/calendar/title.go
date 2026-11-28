package calendar

import (
	"strings"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// SessionTitle is the title sess goes by everywhere it is shown or sent:
// the app's session list and view, exports, and what publishers get. The
// first of these that is known wins:
//
//  1. the title the user gave it (session.json's title_set);
//  2. the calendar event Tomoe matched it to (matches, Tomoe's own cache);
//  3. the subject of the calendar event a companion app matched it to (its
//     calendar.json in the session's folder, read through sessions);
//  4. the name the companion app gave it (title.json);
//  5. the meeting window's title, which the session was saved with;
//  6. the default title ("Teams Meeting 2026-11-06 10:02").
//
// 5 and 6 are sess.Title as saved. matched is the event Tomoe matched sess
// to, or nil. matches or sessions may be nil to skip what they hold. sess
// is not changed.
func SessionTitle(sess *session.Session, sessions *session.Store, matches *Store) (title string, matched *calendar.Event) {
	if sess == nil {
		return "", nil
	}
	if matches != nil && sess.ID != "" {
		if m, err := matches.Load(sess.ID); err == nil && m != nil {
			matched = m.CalendarEvent
		}
	}
	switch {
	case sess.TitleSet && strings.TrimSpace(sess.Title) != "":
		return sess.Title, matched
	case matched != nil && oneLine(matched.Title) != "":
		return oneLine(matched.Title), matched
	}
	if sessions != nil {
		if subject := sessions.CalendarSubject(sess.ID); subject != "" {
			return subject, matched
		}
	}
	if strings.TrimSpace(sess.Title) != "" {
		return sess.Title, matched
	}
	return "Session " + sess.CreatedAt.Format("2006-01-02 15:04"), matched
}

// maxTitle bounds a title taken from a calendar event, in runes (as the
// companion app's subject is bounded).
const maxTitle = 300

// oneLine is s on one line and at most maxTitle runes, as a title is shown.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxTitle {
		s = strings.TrimSpace(string(r[:maxTitle]))
	}
	return s
}

// MatchedInvitees are the names of the people invited to the event Tomoe
// matched session id to (organizer first), or nil: for snapping names read
// from the meeting window to their spelling (see session.Invitees).
// Someone known by address only is left out.
func MatchedInvitees(matches *Store, id string) []string {
	if matches == nil || id == "" {
		return nil
	}
	m, err := matches.Load(id)
	if err != nil || m == nil || m.CalendarEvent == nil {
		return nil
	}
	ev := m.CalendarEvent
	var names []string
	if ev.Organizer != nil && strings.TrimSpace(ev.Organizer.Name) != "" {
		names = append(names, ev.Organizer.Name)
	}
	for _, p := range ev.Participants {
		if strings.TrimSpace(p.Name) != "" {
			names = append(names, p.Name)
		}
	}
	return names
}
