package session

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleVTT = "\ufeffWEBVTT\r\n\r\n" +
	"NOTE written by a test\r\n\r\n" +
	"8f1c0d2a-1/14-0\r\n" +
	"00:00:03.120 --> 00:00:05.480\r\n" +
	"<v Ana Lee>Good morning,</v>\r\n" +
	"<v Ana Lee>everyone.</v>\r\n\r\n" +
	"00:00:05.900 --> 00:00:07.000\r\n" +
	"no voice tag, dropped\r\n\r\n" +
	"00:00:01.000 --> 00:00:02.500\r\n" +
	"<v.loud Ben Ode>Earlier but listed later.</v>\r\n\r\n" +
	"1:02:03,500 --> 1:02:04,000\r\n" +
	"<v Cy Park>Past the hour <i>with</i> a tag\r\n\r\n" +
	"00:00:09.000 --> 00:00:08.000\r\n" +
	"<v Ana Lee>Ends before it starts.</v>\r\n"

func TestParseTeamsVTT(t *testing.T) {
	turns, err := ParseTeamsVTT(strings.NewReader(sampleVTT))
	if err != nil {
		t.Fatal(err)
	}
	want := []TeamsTurn{
		{Speaker: "Ben Ode", Offset: 1, End: 2.5, Text: "Earlier but listed later."},
		{Speaker: "Ana Lee", Offset: 3.12, End: 5.48, Text: "Good morning, everyone."},
		{Speaker: "Ana Lee", Offset: 9, End: 0, Text: "Ends before it starts."},
		{Speaker: "Cy Park", Offset: 3723.5, End: 3724, Text: "Past the hour with a tag"},
	}
	if len(turns) != len(want) {
		t.Fatalf("got %d turns: %+v", len(turns), turns)
	}
	for i, w := range want {
		g := turns[i]
		if g.Speaker != w.Speaker || math.Abs(g.Offset-w.Offset) > 1e-9 || math.Abs(g.End-w.End) > 1e-9 || g.Text != w.Text {
			t.Errorf("turn %d: %+v, want %+v", i, g, w)
		}
	}
}

func TestParseTeamsVTTDecodesEntities(t *testing.T) {
	body := "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n<v Rao &amp; Sons>Q&amp;A: is 3 &lt; 4 &gt; 2? &lt;b&gt;yes&lt;/b&gt;</v>\n"
	turns, err := ParseTeamsVTT(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || turns[0].Speaker != "Rao & Sons" || turns[0].Text != "Q&A: is 3 < 4 > 2? <b>yes</b>" {
		t.Errorf("got %+v", turns)
	}
}

func TestParseTeamsVTTRejects(t *testing.T) {
	for name, body := range map[string]string{
		"not vtt":    "1\n00:00:01,000 --> 00:00:02,000\nhello\n",
		"no speaker": "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nhello\n",
		"empty":      "",
	} {
		if _, err := ParseTeamsVTT(strings.NewReader(body)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// talkAt is a synthetic meeting's lines and the Teams transcript of it,
// whose clock starts lead seconds after the recording's.
func talkAt(lead float64, n int) ([]Segment, []TeamsTurn) {
	vocab := []string{"budget", "roadmap", "launch", "pricing", "hiring", "travel", "review", "quarter", "partner", "vendor", "metric", "target", "deadline", "design", "support"}
	var segs []Segment
	var turns []TeamsTurn
	tm := 5.0
	for i := 0; i < n; i++ {
		who, label := "Ana Lee", "Person 1"
		switch i % 3 {
		case 1:
			who, label = "Ben Ode", "You"
		case 2:
			who, label = "Cy Park", "Person 2"
		}
		var w []string
		for j := 0; j < 12; j++ {
			w = append(w, vocab[(i+j)%len(vocab)])
			if j%4 == 0 {
				w = append(w, fmt.Sprintf("item%d", i*12+j))
			}
		}
		text := strings.Join(w, " ")
		dur := 6 + float64(i%5)
		segs = append(segs, Segment{Speaker: label, StartTime: tm, EndTime: tm + dur - 0.3, Text: text})
		if tm-lead >= 0 {
			turns = append(turns, TeamsTurn{Speaker: who, Offset: tm - lead, End: tm + dur - 0.2 - lead, Text: text})
		}
		tm += dur
	}
	return segs, turns
}

func TestImportTeamsVTTPlacesTheTranscript(t *testing.T) {
	created := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	// Started 95 s into the recording, and 20 minutes before it (the
	// recording began late): both are placed, far past teams-align's
	// ±300 s search.
	for _, lead := range []float64{95, -1200} {
		segs, turns := talkAt(lead, 60)
		sess := &Session{ID: "s1", CreatedAt: created, Segments: segs}
		tr, n, err := ImportTeamsVTT(sess, turns, "Weekly sync")
		if err != nil {
			t.Fatalf("lead %v: %v", lead, err)
		}
		if got := tr.Start.Sub(created).Seconds(); math.Abs(got-lead) > 1.5 {
			t.Errorf("lead %v: placed at %v (%d anchors)", lead, got, n)
		}
		if tr.Writer != TeamsWriterTomoe || tr.Source != teamsSource || tr.Subject != "Weekly sync" || !tr.End.After(tr.Start) {
			t.Errorf("lead %v: %+v", lead, tr)
		}
		// Placed, teams-align needs no further shift and names the people.
		a := AlignTeams(sess.Segments, tr.Spans(created), DefaultTeamsAlignParams())
		if a.ShiftFrom != ShiftFromText || math.Abs(a.Shift) > 1.5 {
			t.Errorf("lead %v: teams-align shift %v from %s", lead, a.Shift, a.ShiftFrom)
		}
		if l := find(a, "Person 2"); l.Proposed != "Cy Park" {
			t.Errorf("lead %v: Person 2 named %q (%s)", lead, l.Proposed, l.Reason)
		}
	}
}

func TestImportTeamsVTTRefusesAnotherMeeting(t *testing.T) {
	segs, _ := talkAt(0, 60)
	_, other := talkAt(0, 60)
	for i := range other {
		other[i].Text = fmt.Sprintf("someone else's meeting line %d said here", i)
	}
	sess := &Session{ID: "s1", CreatedAt: time.Now(), Segments: segs}
	if _, _, err := ImportTeamsVTT(sess, other, ""); !errors.Is(err, ErrTranscriptMismatch) {
		t.Errorf("got %v, want ErrTranscriptMismatch", err)
	}
}

func TestWriteTeamsTranscript(t *testing.T) {
	base := t.TempDir()
	store := NewStore(base)
	if err := os.MkdirAll(filepath.Join(base, "s1"), 0o755); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	segs, turns := talkAt(30, 60)
	tr, _, err := ImportTeamsVTT(&Session{ID: "s1", CreatedAt: created, Segments: segs}, turns, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteTeamsTranscript("s1", tr, false); err != nil {
		t.Fatal(err)
	}
	got := store.TeamsTranscript("s1")
	if got == nil || len(got.Turns) != len(turns) || got.Turns[0].End == 0 {
		t.Fatalf("read back %+v", got)
	}
	// Spans end where the captions do, not at the next caption.
	if sp := got.Spans(created); math.Abs((sp[0].End-sp[0].Start)-(turns[0].End-turns[0].Offset)) > 1e-6 {
		t.Errorf("span %+v, turn %+v", sp[0], turns[0])
	}
	if err := store.WriteTeamsTranscript("s1", tr, false); !errors.Is(err, ErrTeamsExists) {
		t.Errorf("second import without replace: %v", err)
	}
	if err := store.WriteTeamsTranscript("s1", tr, true); err != nil {
		t.Errorf("replace: %v", err)
	}
	// A companion app's file is never replaced, even with replace.
	writeTeams(t, base, "s2", `{"writer":"musubi","source":"teams","start":"2026-11-06T10:00:00Z","turns":[{"speaker":"A B","offset":1}]}`)
	if err := store.WriteTeamsTranscript("s2", tr, true); !errors.Is(err, ErrTeamsExists) {
		t.Errorf("companion file: %v", err)
	}
	if err := store.WriteTeamsTranscript("../s1", tr, true); err == nil {
		t.Error("a path as the session ID was accepted")
	}
}
