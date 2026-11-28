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
	got := foldSmallSpeakers(tl, 2)
	want := []int{0, 1, 1, 3}
	for i, g := range got {
		if g.Speaker != want[i] {
			t.Errorf("turn %d: speaker %d, want %d", i, g.Speaker, want[i])
		}
	}
	if tl.Turns[1].Speaker != 2 {
		t.Error("the timeline's own turns changed")
	}
	if got := foldSmallSpeakers(tl, 0); got[1].Speaker != 2 {
		t.Error("minSeconds 0 folded a speaker")
	}
	// Nobody large enough: nothing to fold into.
	if got := foldSmallSpeakers(tl, 100); got[1].Speaker != 2 {
		t.Error("folded with no speaker of minSeconds")
	}
}

func nWords(n int) string { return strings.TrimSpace(strings.Repeat("w ", n)) }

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

func TestApplyFoldsLive(t *testing.T) {
	tl := Timeline{
		Turns: []session.DiarizeSegment{
			{Start: 0, End: 30, Speaker: 0},
			{Start: 31, End: 32, Speaker: 4}, // a 1 s flicker of a voice like speaker 0's
			{Start: 33, End: 60, Speaker: 1},
		},
		Labels:  map[int]string{0: "Person 1", 1: "Person 2", 4: "Person 5"},
		Voices:  map[int]voices.Voice{0: voiceOf(1, 0), 1: voiceOf(0, 1), 4: voiceOf(0.9, 0.1)},
		Through: 70,
	}
	newSegs := func() []session.Segment {
		return []session.Segment{
			{Speaker: NewSpeakerLabel, LiveSpeaker: "Person 3", Text: nWords(40), StartTime: 2, EndTime: 28, Source: "monitor"},
			{Speaker: NewSpeakerLabel, LiveSpeaker: "Person 3", Text: nWords(3), StartTime: 31, EndTime: 32, Source: "monitor"},
			{Speaker: NewSpeakerLabel, LiveSpeaker: "Person 4", Text: nWords(40), StartTime: 34, EndTime: 59, Source: "monitor"},
		}
	}
	for _, tc := range []struct {
		fold bool
		want string
	}{{true, "Person 1"}, {false, "Person 5"}} {
		d := &SessionDiarizer{lock: &sync.Mutex{}, sess: &session.Session{Segments: newSegs()}, liveFold: tc.fold,
			minSeconds: 2, minWords: 20, liveTo: map[string]string{}, renames: map[int]string{}}
		d.apply(tl)
		if got := d.sess.Segments[1].Speaker; got != tc.want {
			t.Errorf("fold %v: flicker line shows %q, want %q", tc.fold, got, tc.want)
		}
		if got := d.sess.Segments[2].Speaker; got != "Person 2" {
			t.Errorf("fold %v: a large speaker's line shows %q", tc.fold, got)
		}
	}
	// A flicker of a few words that the voice fold leaves (its voice is
	// unknown) still takes a neighbour's label once it's been shown 20 s:
	// the next line's, as the previous one ended over 2 s before.
	tl.Voices = map[int]voices.Voice{0: voiceOf(1, 0), 1: voiceOf(0, 1)}
	d := &SessionDiarizer{lock: &sync.Mutex{}, sess: &session.Session{Segments: newSegs()}, liveFold: true,
		minSeconds: 2, minWords: 20, liveTo: map[string]string{}, renames: map[int]string{}}
	d.apply(tl)
	if got := d.sess.Segments[1].Speaker; got != "Person 2" {
		t.Errorf("few-word label shows %q, want the next line's", got)
	}
	// The final timeline is applied as it is (Finish folds it itself).
	tl.Final = true
	d = &SessionDiarizer{lock: &sync.Mutex{}, sess: &session.Session{Segments: newSegs()}, liveFold: true,
		minSeconds: 2, minWords: 20, liveTo: map[string]string{}, renames: map[int]string{}}
	d.timeline = &tl
	d.relabelLocked()
	if got := d.sess.Segments[1].Speaker; got != "Person 5" {
		t.Errorf("final timeline: %q, want Person 5 left to Finish", got)
	}
}
