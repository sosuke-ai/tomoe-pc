package calendar

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

func TestSessionTitlePrecedence(t *testing.T) {
	at := time.Date(2026, 11, 6, 10, 2, 0, 0, time.UTC)
	type files struct {
		tomoe    string // Tomoe's own match's title; "" for none
		calendar string // calendar.json subject; "" for no file
		given    string // title.json title; "" for no file
	}
	tests := []struct {
		name     string
		sess     session.Session
		files    files
		want     string
		wantTomo bool
	}{
		{"user's title wins over everything", session.Session{Title: "Our notes", TitleSet: true},
			files{"Analytical engines", "Planning sync", "Talk about engines"}, "Our notes", true},
		{"Tomoe's match before the companion app's", session.Session{Title: "Teams Meeting 2026-11-06 10:02"},
			files{"Analytical  engines", "Planning sync", "Talk about engines"}, "Analytical engines", true},
		{"calendar.json before title.json", session.Session{Title: "Teams Meeting 2026-11-06 10:02"},
			files{"", "Planning sync", "Talk about engines"}, "Planning sync", false},
		{"title.json before the window's", session.Session{Title: "Weekly sync | Microsoft Teams"},
			files{"", "", "Talk about engines"}, "Talk about engines", false},
		{"the meeting window's title as saved", session.Session{Title: "Weekly sync | Microsoft Teams"},
			files{}, "Weekly sync | Microsoft Teams", false},
		{"the default title as saved", session.Session{Title: "Teams Meeting 2026-11-06 10:02"},
			files{}, "Teams Meeting 2026-11-06 10:02", false},
		{"a default when there's none", session.Session{}, files{}, "Session 2026-11-06 10:02", false},
		{"an empty user title doesn't count", session.Session{TitleSet: true},
			files{"Analytical engines", "", ""}, "Analytical engines", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			sessions := session.NewStore(base)
			matches := NewStore(t.TempDir())
			sess := tt.sess
			sess.ID, sess.CreatedAt = "s1", at
			if err := sessions.Save(&sess); err != nil {
				t.Fatal(err)
			}
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(base, "s1", name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tt.files.calendar != "" {
				write("calendar.json", `{"writer":"musubi","subject":"`+tt.files.calendar+`"}`)
			}
			if tt.files.given != "" {
				write("title.json", `{"writer":"musubi","title":"`+tt.files.given+`","source":"generated"}`)
			}
			if tt.files.tomoe != "" {
				if err := matches.Save(&CachedMatch{SessionID: "s1", CalendarEvent: &calendar.Event{Title: tt.files.tomoe}}); err != nil {
					t.Fatal(err)
				}
			}
			before := sess
			got, matched := SessionTitle(&sess, sessions, matches)
			if got != tt.want {
				t.Errorf("SessionTitle = %q, want %q", got, tt.want)
			}
			if (matched != nil) != tt.wantTomo {
				t.Errorf("matched = %+v, want one: %v", matched, tt.wantTomo)
			}
			if sess.Title != before.Title {
				t.Errorf("the session was changed: %q", sess.Title)
			}
		})
	}
}

func TestSessionTitleNilStores(t *testing.T) {
	sess := &session.Session{ID: "s1", Title: "Teams Meeting 2026-11-06 10:02"}
	if got, ev := SessionTitle(sess, nil, nil); got != sess.Title || ev != nil {
		t.Errorf("SessionTitle = %q, %+v", got, ev)
	}
	if got, _ := SessionTitle(nil, nil, nil); got != "" {
		t.Errorf("nil session: %q", got)
	}
}

func TestSessionTitleLongEventTitle(t *testing.T) {
	matches := NewStore(t.TempDir())
	if err := matches.Save(&CachedMatch{SessionID: "s1", CalendarEvent: &calendar.Event{Title: strings.Repeat("é", maxTitle+40) + "\nnext line"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := SessionTitle(&session.Session{ID: "s1"}, nil, matches)
	if n := len([]rune(got)); n != maxTitle || strings.Contains(got, "\n") {
		t.Errorf("title of %d runes: %q", n, got)
	}
}

func TestMatchedInvitees(t *testing.T) {
	matches := NewStore(t.TempDir())
	if got := MatchedInvitees(matches, "s1"); got != nil {
		t.Errorf("no match: %v", got)
	}
	if err := matches.Save(&CachedMatch{SessionID: "s1", CalendarEvent: &calendar.Event{
		Title:        "Analytical engines",
		Organizer:    &calendar.Participant{Name: "Ada Lovelace", Email: "ada@example.com"},
		Participants: []calendar.Participant{{Name: "Ada Lovelace"}, {Email: "alan@example.com"}, {Name: "Grace Hopper"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(MatchedInvitees(matches, "s1"), "|"); got != "Ada Lovelace|Ada Lovelace|Grace Hopper" {
		t.Errorf("MatchedInvitees = %q (session.Invitees removes the repeat)", got)
	}
	if got := MatchedInvitees(nil, "s1"); got != nil {
		t.Errorf("no store: %v", got)
	}
}
