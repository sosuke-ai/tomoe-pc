package diarize

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/internal/voices"
)

// teamsMeeting is a synthetic 10-turn-per-minute meeting: the recording's
// lines and the Teams transcript of it, whose clock starts lead seconds
// into the recording. Turn i is spoken by who(i), the owner's turns are
// the mic's "You" lines.
func teamsMeeting(n int, lead float64, who func(i int) string) (*session.Session, *session.TeamsTranscript) {
	vocab := []string{"budget", "roadmap", "launch", "pricing", "hiring", "travel", "review", "quarter", "partner", "vendor", "metric", "target", "deadline", "design", "support"}
	created := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	sess := &session.Session{ID: "m1", CreatedAt: created}
	tr := &session.TeamsTranscript{Writer: session.TeamsWriterTomoe, Source: "teams", Start: created.Add(time.Duration(lead * float64(time.Second)))}
	tm := 0.0
	for i := 0; i < n; i++ {
		var w []string
		for j := 0; j < 12; j++ {
			w = append(w, vocab[(i+j)%len(vocab)])
			if j%4 == 0 {
				w = append(w, fmt.Sprintf("item%d", i*12+j))
			}
		}
		text := strings.Join(w, " ")
		name := who(i)
		label, src := "Person 1", "monitor"
		if name == "Owen Hale" {
			label, src = "You", "mic"
		}
		sess.Segments = append(sess.Segments, session.Segment{Speaker: label, Source: src, StartTime: tm + 0.1, EndTime: tm + 5.8, Text: text})
		tr.Turns = append(tr.Turns, session.TeamsTurn{Speaker: name, Offset: tm - lead, End: tm + 5.9 - lead, Text: text})
		tm += 6
	}
	return sess, tr
}

func TestTeamsSpeakerAt(t *testing.T) {
	people := []string{"Ana Lee", "Owen Hale", "Room - Oslo 4 (5)", "Ben Ode"}
	sess, tr := teamsMeeting(60, 42, func(i int) string { return people[i%len(people)] })
	who := TeamsSpeakerAt(sess, tr)
	if who == nil {
		t.Fatal("transcript not placed")
	}
	for i := 4; i < 40; i++ {
		at := float64(i)*6 + 3
		want := people[i%len(people)]
		if want == "Owen Hale" || IsRoomTile(want) {
			want = "" // the owner is on the mic; a room is several people
		}
		if got := who(at); got != want {
			t.Errorf("t=%v: %q, want %q", at, got, want)
		}
	}
	// Between captions nobody is speaking.
	if got := who(4*6 + 5.95); got != "" {
		t.Errorf("between captions: %q", got)
	}

	// Two people captioned at once: neither is credited.
	tr.Turns = append(tr.Turns, session.TeamsTurn{Speaker: "Cy Park", Offset: tr.Turns[8].Offset + 1, End: tr.Turns[8].Offset + 3, Text: "also"})
	who = TeamsSpeakerAt(sess, tr)
	if got := who(8*6 + 2); got != "" {
		t.Errorf("overlap: %q", got)
	}

	// Another meeting's transcript: not placed, nothing credited.
	for i := range tr.Turns {
		tr.Turns[i].Text = fmt.Sprintf("other meeting %d words", i)
	}
	if TeamsSpeakerAt(sess, tr) != nil {
		t.Error("a transcript that doesn't match was placed")
	}
}

func TestVoicesFromTeams(t *testing.T) {
	// One window per 6 s turn, its one local speaker talking throughout,
	// each person's fingerprints along their own axis.
	people := []string{"Ana Lee", "Ben Ode"}
	sess, tr := teamsMeeting(60, 0, func(i int) string { return people[i%2] })
	frames := make([][]int8, 60)
	for f := range frames {
		frames[f] = []int8{1}
	}
	// 10 frames a second, so a window's frames sample its turn finely.
	p := &Prepared{Meta: Meta{SampleRate: 10, WindowSize: 60, WindowShift: 60, ReceptiveFieldSize: 1, ReceptiveFieldShift: 1}, NumSamples: 3600}
	for c := 0; c < 60; c++ {
		p.Labels = append(p.Labels, frames)
		p.Pairs = append(p.Pairs, ChunkSpeaker{Chunk: c})
		e := make([]float32, 4)
		e[c%2] = 1
		p.Embeddings = append(p.Embeddings, e)
	}
	learned := voicesBy(p, 0, TeamsSpeakerAt(sess, tr), voices.FromTeams)
	if len(learned) != 2 {
		t.Fatalf("learned %d voices: %+v", len(learned), learned)
	}
	for _, l := range learned {
		axis := 0
		if l.Name == "Ben Ode" {
			axis = 1
		}
		if l.Source != voices.FromTeams || l.Voice.N < 25 || l.Voice.Centroid()[axis] < 0.99 {
			t.Errorf("%s: source %s, %d fingerprints, centroid %v", l.Name, l.Source, l.Voice.N, l.Voice.Centroid())
		}
	}
}

func TestMergeLearned(t *testing.T) {
	in := []voices.Learned{
		{Name: "Ana Lee", Source: voices.FromTile, Voice: voiceAlong(0, 5)},
		{Name: "Ben Ode", Source: voices.FromNamed, Voice: voiceAlong(1, 5)},
		{Name: "Ana Lee", Source: voices.FromTeams, Voice: voiceAlong(0, 7)},
		{Name: "Ben Ode", Source: voices.FromNamed, Voice: voiceAlong(1, 2)},
		{Name: "Cy Park", Source: voices.FromTeams, Voice: voiceAlong(2, 9)},
	}
	out := mergeLearned(in)
	if len(out) != 4 {
		t.Fatalf("%d entries: %+v", len(out), out)
	}
	if out[0].Name != "Ana Lee" || out[0].Source != voices.FromTile || out[0].Voice.N != 12 {
		t.Errorf("Teams voice not pooled into the tile's: %+v", out[0])
	}
	if out[1].Voice.N != 5 || out[2].Voice.N != 2 {
		t.Errorf("non-Teams duplicates changed: %+v %+v", out[1], out[2])
	}
	if out[3].Name != "Cy Park" || out[3].Source != voices.FromTeams {
		t.Errorf("Teams-only voice: %+v", out[3])
	}
}
