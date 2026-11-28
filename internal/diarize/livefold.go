package diarize

import (
	"math"

	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/internal/voices"
)

// Live folding (MeetingConfig.LiveFoldSmallSpeakers): during the meeting,
// what the final labels absorb (Prepared.AbsorbSmallClusters,
// session.AbsorbSmallSpeakers) is shown absorbed too, once it's had time
// to grow. Without it the transcript showed every flicker the reclusters
// found: on 19 recorded meetings with a Teams transcript, 265 persons by
// the end where 69 people spoke (189 not a distinct person, nearly all of
// them clusters with under 2 s of speech or labels with under 20 words).
// With it: 85, of which 15 not a distinct person, with a real new voice
// getting a label of its own about as quickly as before (median 8 s, 90%
// within 18 s). Only what's shown during the meeting changes: the final
// labels are unaffected.

// liveFoldAge is how long after its first turn a timeline speaker with
// less than MinSpeakerSeconds of speech is still shown as itself
// (seconds): a new voice starts small, so it shows at once, and folds into
// the voice it's most like only if it hasn't grown by then.
const liveFoldAge = 10.0

// liveAbsorbAge is how long a label with fewer than MinSpeakerWords words
// is shown before its lines take a neighbouring line's label (seconds,
// from the end of its first line).
const liveAbsorbAge = 20.0

// foldSmallSpeakers returns tl's turns with every speaker that has spoken
// less than minSeconds in all, and started at least liveFoldAge before
// through (in the turns' time), given to the speaker with minSeconds or
// more whose voice is most like theirs (tl.Voices). Speakers keep reports
// true for (the user named them), speakers without a voice, and every
// speaker when none is that large are left as they are.
func foldSmallSpeakers(tl Timeline, through, minSeconds float64, keep func(speaker int) bool) []session.DiarizeSegment {
	if minSeconds <= 0 || len(tl.Turns) == 0 {
		return tl.Turns
	}
	spoke := map[int]float64{}
	first := map[int]float64{}
	for _, t := range tl.Turns {
		spoke[t.Speaker] += t.End - t.Start
		if f, ok := first[t.Speaker]; !ok || t.Start < f {
			first[t.Speaker] = t.Start
		}
	}
	large := map[int][]float32{}
	for k, s := range spoke {
		if s >= minSeconds {
			if c := tl.Voices[k].Centroid(); c != nil {
				large[k] = c
			}
		}
	}
	if len(large) == 0 {
		return tl.Turns
	}
	into := map[int]int{}
	for k, s := range spoke {
		if s >= minSeconds || through-first[k] < liveFoldAge || (keep != nil && keep(k)) {
			continue
		}
		c := tl.Voices[k].Centroid()
		if c == nil {
			continue
		}
		best, bestSim := -1, math.Inf(-1)
		for j, cj := range large {
			if sim := voices.Similarity(c, cj); sim > bestSim || (sim == bestSim && j < best) {
				best, bestSim = j, sim
			}
		}
		into[k] = best
	}
	if len(into) == 0 {
		return tl.Turns
	}
	out := make([]session.DiarizeSegment, len(tl.Turns))
	for i, t := range tl.Turns {
		if j, ok := into[t.Speaker]; ok {
			t.Speaker = j
		}
		out[i] = t
	}
	return out
}

// absorbSmallLabels gives the lines labels names (by index into segs; ""
// for lines left as they are) of a label with fewer than minWords words
// among them, shown since at least liveAbsorbAge before through (session
// time), a neighbouring line's label, as session.AbsorbSmallSpeakers does
// after the meeting. Labels keep reports true for are left alone.
func absorbSmallLabels(segs []session.Segment, labels []string, minWords int, through float64, keep func(label string) bool) {
	if minWords <= 0 {
		return
	}
	var idx []int
	var lines []session.Segment
	since := map[string]float64{}
	for i, l := range labels {
		if l == "" {
			continue
		}
		s := segs[i]
		s.Speaker = l
		idx = append(idx, i)
		lines = append(lines, s)
		if f, ok := since[l]; !ok || s.EndTime < f {
			since[l] = s.EndTime
		}
	}
	session.AbsorbSmallSpeakers(lines, minWords, func(label string) bool {
		return through-since[label] < liveAbsorbAge || (keep != nil && keep(label))
	})
	for j, i := range idx {
		labels[i] = lines[j].Speaker
	}
}
