package diarize

import (
	"strings"
	"sync"
	"testing"

	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/internal/voices"
)

func voiceOf(v ...float32) voices.Voice {
	var x voices.Voice
	x.Add(v)
	return x
}

func nWords(n int) string { return strings.TrimSpace(strings.Repeat("w ", n)) }

func TestFoldSmallSpeakers(t *testing.T) {
	tl := Timeline{
		Turns: []session.DiarizeSegment{
			{Start: 0, End: 30, Speaker: 0},
			{Start: 4, End: 5, Speaker: 2}, // 1 s, long ago: a flicker
			{Start: 30, End: 50, Speaker: 1},
			{Start: 55, End: 56, Speaker: 3}, // 1 s, just now: maybe someone new
		},
		Voices: map[int]voices.Voice{
			0: voiceOf(1, 0, 0),
			1: voiceOf(0, 1, 0),
			2: voiceOf(0.1, 0.9, 0),
			3: voiceOf(1, 0, 0),
		},
		Through: 60,
	}
	got := foldSmallSpeakers(tl, 60, 2, nil)
	want := []int{0, 1, 1, 3}
	for i, g := range got {
		if g.Speaker != want[i] {
			t.Errorf("turn %d: speaker %d, want %d", i, g.Speaker, want[i])
		}
	}
	if tl.Turns[1].Speaker != 2 {
		t.Error("the timeline's own turns changed")
	}
	if got := foldSmallSpeakers(tl, 60, 2, func(k int) bool { return k == 2 }); got[1].Speaker != 2 {
		t.Error("a speaker the user named was folded")
	}
	if got := foldSmallSpeakers(tl, 60, 0, nil); got[1].Speaker != 2 {
		t.Error("minSeconds 0 folded a speaker")
	}
	// Nobody large enough: nothing to fold into.
	if got := foldSmallSpeakers(tl, 60, 100, nil); got[1].Speaker != 2 {
		t.Error("folded with no speaker of minSeconds")
	}
}

func TestAbsorbSmallLabels(t *testing.T) {
	segs := []session.Segment{
		{Text: nWords(30), StartTime: 0, EndTime: 10, Source: "monitor"},
		{Text: nWords(3), StartTime: 10.5, EndTime: 12, Source: "monitor"},   // small, shown long ago
		{Text: nWords(30), StartTime: 13, EndTime: 25, Source: "monitor"},    //
		{Text: nWords(2), StartTime: 50, EndTime: 52, Source: "monitor"},     // small, just shown
		{Text: nWords(4), StartTime: 12.5, EndTime: 12.9, Source: "monitor"}, // small, renamed
		{Text: nWords(9), StartTime: 60, EndTime: 62, Source: "monitor"},     // not covered yet
	}
	labels := []string{"Person 1", "Person 5", "Person 1", "Person 7", "Ana", ""}
	absorbSmallLabels(segs, labels, 20, 60, func(l string) bool { return l == "Ana" })
	want := []string{"Person 1", "Person 1", "Person 1", "Person 7", "Ana", ""}
	for i := range want {
		if labels[i] != want[i] {
			t.Errorf("line %d: %q, want %q", i, labels[i], want[i])
		}
	}
}

// liveFixture is a minute of meeting: two people, a 1 s flicker of a voice
// like the first one's at 31 s, and at 66 s someone new who has said only
// a few words.
func liveFixture() (Timeline, func() []session.Segment) {
	tl := Timeline{
		Turns: []session.DiarizeSegment{
			{Start: 0, End: 30, Speaker: 0},
			{Start: 31, End: 32, Speaker: 4},
			{Start: 33, End: 60, Speaker: 1},
			{Start: 66, End: 67, Speaker: 6},
		},
		Labels:  map[int]string{0: "Person 1", 1: "Person 2", 4: "Person 5", 6: "Person 7"},
		Voices:  map[int]voices.Voice{0: voiceOf(1, 0), 1: voiceOf(0, 1), 4: voiceOf(0.9, 0.1), 6: voiceOf(0.8, 0.2)},
		Through: 70,
	}
	segs := func() []session.Segment {
		return []session.Segment{
			{Speaker: NewSpeakerLabel, LiveSpeaker: "Person 3", Text: nWords(40), StartTime: 2, EndTime: 28, Source: "monitor"},
			{Speaker: NewSpeakerLabel, LiveSpeaker: "Person 3", Text: nWords(3), StartTime: 31, EndTime: 32, Source: "monitor"},
			{Speaker: NewSpeakerLabel, LiveSpeaker: "Person 4", Text: nWords(40), StartTime: 34, EndTime: 59, Source: "monitor"},
			{Speaker: NewSpeakerLabel, LiveSpeaker: "Person 8", Text: nWords(4), StartTime: 66, EndTime: 67, Source: "monitor"},
		}
	}
	return tl, segs
}

func liveDiarizer(fold bool, segs []session.Segment) *SessionDiarizer {
	return &SessionDiarizer{lock: &sync.Mutex{}, sess: &session.Session{Segments: segs}, liveFold: fold,
		minSeconds: 2, minWords: 20, liveTo: map[string]string{}, renames: map[int]string{}}
}

func TestApplyFoldsLive(t *testing.T) {
	tl, segs := liveFixture()
	for _, tc := range []struct {
		fold bool
		want []string
	}{
		// Folded: the flicker shows as the voice it's most like; the new
		// voice (started 4 s ago, 4 words for 3 s) keeps its own label.
		{true, []string{"Person 1", "Person 1", "Person 2", "Person 7"}},
		// Setting off: every speaker the recluster found, as before.
		{false, []string{"Person 1", "Person 5", "Person 2", "Person 7"}},
	} {
		d := liveDiarizer(tc.fold, segs())
		d.apply(tl)
		for i, w := range tc.want {
			if got := d.sess.Segments[i].Speaker; got != w {
				t.Errorf("fold %v: line %d shows %q, want %q", tc.fold, i, got, w)
			}
		}
	}

	// A flicker of a few words the voice fold leaves (its voice is unknown)
	// still takes a neighbour's label once it's been shown 20 s: the next
	// line's, as the previous one ended over 2 s before.
	noVoice := tl
	noVoice.Voices = map[int]voices.Voice{0: voiceOf(1, 0), 1: voiceOf(0, 1)}
	d := liveDiarizer(true, segs())
	d.apply(noVoice)
	if got := d.sess.Segments[1].Speaker; got != "Person 2" {
		t.Errorf("few-word label shows %q, want the next line's", got)
	}
	if got := d.sess.Segments[3].Speaker; got != "Person 7" {
		t.Errorf("new few-word label shows %q, want its own", got)
	}
}

func TestApplyNeverFoldsRenamed(t *testing.T) {
	tl, segs := liveFixture()
	d := liveDiarizer(true, segs())
	d.renames[4] = "Ana Lopez"
	d.apply(tl)
	if got := d.sess.Segments[1].Speaker; got != "Ana Lopez" {
		t.Errorf("a speaker the user named shows %q, want their name", got)
	}
}

func TestFinalTimelineNotFolded(t *testing.T) {
	// Finish applies the final timeline (relabelLocked) as it is, then
	// absorbs small speakers its own way.
	tl, segs := liveFixture()
	tl.Final, tl.Through = true, 1e18
	d := liveDiarizer(true, segs())
	d.timeline = &tl
	d.relabelLocked()
	for i, w := range []string{"Person 1", "Person 5", "Person 2", "Person 7"} {
		if got := d.sess.Segments[i].Speaker; got != w {
			t.Errorf("line %d: %q, want %q as without the setting", i, got, w)
		}
	}
}
