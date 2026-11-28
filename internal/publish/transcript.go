package publish

import (
	"math"
	"sort"
	"strings"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/publish"
)

// FromSession is sess as publishers get it. store and dir (the session's
// folder) supply what a companion app wrote beside it: the calendar
// event's subject and invitees, the Teams transcript's subject. matches
// (nil skips it) is Tomoe's own calendar match cache, whose event comes
// first. yourName ([output] your_name) names the user's own lines; ""
// keeps "You".
func FromSession(store *session.Store, matches *icalendar.Store, dir string, sess *session.Session, yourName string) publish.Transcript {
	t := publish.Transcript{
		SessionID:       sess.ID,
		Title:           sess.Title,
		StartedAt:       sess.CreatedAt,
		EndedAt:         sess.EndedAt,
		DurationSeconds: sess.Duration,
		Platform:        sess.Platform,
		Language:        sess.Language,
		Segments:        []publish.Segment{},
	}
	// As the app shows it (see icalendar.SessionTitle).
	var matched *calendar.Event
	t.Title, matched = icalendar.SessionTitle(sess, store, matches)
	if store != nil {
		t.CalendarTitle = store.CalendarSubject(sess.ID)
		if teams := store.TeamsTranscript(sess.ID); teams != nil {
			t.TeamsTitle = strings.Join(strings.Fields(teams.Subject), " ")
		}
	}
	if matched != nil {
		// Tomoe's own match: its event, and the people invited to it.
		t.CalendarTitle = strings.Join(strings.Fields(matched.Title), " ")
		t.Attendees = attendees(matched)
	} else if dir != "" {
		for _, name := range session.ReadCalendarInvitees(dir) {
			t.Attendees = append(t.Attendees, publish.Person{Name: name})
		}
	}

	segs := append([]session.Segment(nil), sess.Segments...)
	sort.SliceStable(segs, func(i, j int) bool { return segs[i].StartTime < segs[j].StartTime })
	for _, seg := range segs {
		text := strings.TrimSpace(seg.Text)
		if text == "" || seg.Status == session.StatusRemoved {
			continue
		}
		start := millis(seg.StartTime)
		speaker := seg.Speaker
		if seg.Speaker != "" {
			speaker = session.SpeakerName(seg, yourName)
		}
		out := publish.Segment{
			StartMS: start,
			EndMS:   max(millis(seg.EndTime), start),
			Speaker: speaker,
			You:     seg.Source == "mic",
			Text:    text,
		}
		if seg.Language != sess.Language {
			out.Language = seg.Language
		}
		t.Segments = append(t.Segments, out)
	}

	var vtt strings.Builder
	shown := *sess
	shown.Title = t.Title
	if session.ExportVTT(&shown, &vtt, session.VTTOptions{YourName: yourName, Note: true}) == nil {
		t.Formats.VTT = vtt.String()
	}
	return t
}

// attendees is the people invited to ev by name: the organizer, then
// each participant, once each. Someone listed by address only goes by
// the address.
func attendees(ev *calendar.Event) []publish.Person {
	people := ev.Participants
	if ev.Organizer != nil {
		people = append([]calendar.Participant{*ev.Organizer}, people...)
	}
	var out []publish.Person
	seen := map[string]bool{}
	for _, p := range people {
		name := strings.Join(strings.Fields(p.Name), " ")
		if name == "" {
			name = strings.TrimSpace(p.Email)
		}
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, publish.Person{Name: name})
	}
	return out
}

// millis is seconds as whole milliseconds, never negative.
func millis(seconds float64) int64 {
	if seconds <= 0 || math.IsNaN(seconds) {
		return 0
	}
	return int64(math.Round(seconds * 1000))
}
