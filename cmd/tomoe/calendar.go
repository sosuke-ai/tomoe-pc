package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

func init() {
	calendarCmd.Flags().String("date", "", "Day to show, YYYY-MM-DD (default today)")
	calendarCmd.Flags().Bool("refresh", false, "Ask the calendar plug-ins for the day again instead of using what they said before")
	rootCmd.AddCommand(calendarCmd)
}

var calendarCmd = &cobra.Command{
	Use:   "calendar",
	Short: "Show a day's calendar events and the recordings matched to them",
	Long: `Show today's (or --date's) events from every calendar source in
config.toml, and which saved recording was matched to each. Recordings
from that day are matched as it goes. See docs/calendar.md.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		date, _ := cmd.Flags().GetString("date")
		refresh, _ := cmd.Flags().GetBool("refresh")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return showCalendar(ctx, cmd.OutOrStdout(), os.Stderr, date, refresh)
	},
}

// showCalendar prints date's events (today's when "") to out, logging what
// the sources say to log.
func showCalendar(ctx context.Context, out, log io.Writer, date string, refresh bool) error {
	cfg, err := config.Load(config.Path())
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	if len(cfg.Calendar.Sources()) == 0 {
		_, _ = fmt.Fprintf(out, "No calendar is set up. In %s, set [calendar] enabled = true and add a [[calendar.ical]] or a [[calendar.plugin]] (see docs/calendar.md).\n", config.Path())
		return nil
	}
	svc := icalendar.New(cfg.Calendar, log)
	if date == "" {
		date = svc.Today()
	}
	days, err := svc.Day(ctx, date, refresh)
	if err != nil {
		return err
	}

	// Match the day's recordings as we go; a match made before is kept
	// unless the calendar was just asked again.
	store := session.NewStore(config.SessionDir())
	all, err := store.List()
	if err != nil {
		return fmt.Errorf("listing sessions: %w", err)
	}
	var recordings []*session.Session
	for _, sess := range all {
		if svc.DayOf(sess.CreatedAt) == date {
			recordings = append(recordings, sess)
		}
	}
	sort.Slice(recordings, func(i, j int) bool { return recordings[i].CreatedAt.Before(recordings[j].CreatedAt) })
	matchedTo := map[string][]*session.Session{}
	var unmatched []*session.Session
	for _, sess := range recordings {
		if refresh {
			svc.MatchAgain(ctx, sess)
		} else {
			svc.Rematch(ctx, sess)
		}
		if ev := svc.Matched(sess.ID); ev != nil {
			key := eventKey(ev.Provider, *ev)
			matchedTo[key] = append(matchedTo[key], sess)
		} else {
			unmatched = append(unmatched, sess)
		}
	}

	day, _ := time.ParseInLocation("2006-01-02", date, time.Local)
	zone := icalendar.LocalZone()
	if zone == "" {
		zone = day.Format("MST")
	}
	_, _ = fmt.Fprintf(out, "%s (%s)\n", day.Format("Monday 2 January 2006"), zone)
	for _, d := range days {
		kind := "ICS feed"
		if d.Plugin {
			kind = "plug-in"
			if !d.FetchedAt.IsZero() {
				kind += ", asked " + d.FetchedAt.In(time.Local).Format("2006-01-02 15:04")
			}
		}
		_, _ = fmt.Fprintf(out, "\n%s (%s)\n", d.Name, kind)
		if d.Err != nil {
			_, _ = fmt.Fprintf(out, "  couldn't get the day's events: %v\n", d.Err)
			continue
		}
		if len(d.Events) == 0 {
			_, _ = fmt.Fprintln(out, "  no events")
			continue
		}
		events := append([]calendar.Event(nil), d.Events...)
		sort.SliceStable(events, func(i, j int) bool { return events[i].StartTime.Before(events[j].StartTime) })
		for _, ev := range events {
			_, _ = fmt.Fprintf(out, "  %-13s %s\n", eventWhen(ev), eventLine(ev))
			for _, sess := range matchedTo[eventKey(d.Name, ev)] {
				_, _ = fmt.Fprintf(out, "  %-13s recorded: %s\n", "", recordingLine(sess, store))
			}
		}
	}
	defer svc.Prune() // keep_days: a past day asked for here isn't kept
	if len(recordings) > 0 && len(unmatched) > 0 {
		_, _ = fmt.Fprintln(out, "\nRecordings not matched to an event")
		for _, sess := range unmatched {
			_, _ = fmt.Fprintf(out, "  %s\n", recordingLine(sess, store))
		}
	} else if len(recordings) == 0 {
		_, _ = fmt.Fprintln(out, "\nNo recordings that day.")
	}
	return nil
}

// eventKey tells one source's events apart: by its id when it has one.
func eventKey(source string, ev calendar.Event) string {
	if ev.EventID != "" {
		return source + "\x00" + ev.EventID
	}
	return source + "\x00" + ev.Title + "\x00" + ev.StartTime.UTC().Format(time.RFC3339)
}

// eventWhen is an event's local times: "10:00-10:30", or "all day".
func eventWhen(ev calendar.Event) string {
	if ev.AllDay {
		return "all day"
	}
	return ev.StartTime.In(time.Local).Format("15:04") + "-" + ev.EndTime.In(time.Local).Format("15:04")
}

// eventLine is an event's title and what else is known about it.
func eventLine(ev calendar.Event) string {
	parts := []string{strings.Join(strings.Fields(ev.Title), " ")}
	if ev.Platform != "" {
		parts = append(parts, ev.Platform)
	}
	if n := max(ev.ParticipantCount, len(ev.Participants)); n > 0 {
		parts = append(parts, fmt.Sprintf("%d invited", n))
	}
	switch ev.Status {
	case calendar.StatusCancelled:
		parts = append(parts, "cancelled")
	case calendar.StatusTentative:
		parts = append(parts, "tentative")
	}
	if ev.MyResponse == calendar.ResponseDeclined {
		parts = append(parts, "you declined")
	}
	return strings.Join(parts, " · ")
}

// recordingLine names a saved recording: when it started, how long it ran,
// its title, and its id's start (enough for the other session commands).
func recordingLine(sess *session.Session, store *session.Store) string {
	title, _ := icalendar.SessionTitle(sess, store, icalendar.DefaultStore())
	id := sess.ID
	if len(id) > 8 {
		id = id[:8]
	}
	return fmt.Sprintf("%s, %s  %q  (%s)", sess.CreatedAt.In(time.Local).Format("15:04"), runFor(sess.Duration), title, id)
}

// runFor is how long a recording ran, roughly: "28 min", "45 s".
func runFor(seconds float64) string {
	if seconds < 60 {
		return fmt.Sprintf("%.0f s", seconds)
	}
	return fmt.Sprintf("%.0f min", seconds/60)
}
