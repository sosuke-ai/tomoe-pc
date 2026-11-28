package diarize

import (
	"errors"
	"math"
	"sort"
	"sync"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/models"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// ErrDiarizeDuringMeetingOff means MeetingConfig.DiarizeDuringMeeting is
// off, so a saved meeting is diarized the previous way instead.
var ErrDiarizeDuringMeetingOff = errors.New("diarizing during the meeting is off")

// DiarizeSaved diarizes a saved meeting's system audio the way a meeting is
// diarized while it's recorded (MeetingConfig.DiarizeDuringMeeting), all at
// once: monitor is the system-audio track (16 kHz mono), starting offset
// seconds into the session. The session's lines are relabeled (named from
// the meeting window's saved reads, hints, and from voice profiles when
// they're on), voice profiles learn from the meeting as at a meeting's end,
// and the fingerprints are saved in dir (diarization.gob), so the meeting
// can be rediarized or teach profiles later. sess is changed in place;
// the caller saves it.
func DiarizeSaved(m config.MeetingConfig, status *models.Status, lang, dir string, sess *session.Session, monitor []float32, offset float64, hints []Hint) error {
	if !m.DiarizeDuringMeeting {
		return ErrDiarizeDuringMeetingOff
	}
	if len(monitor) == 0 {
		return errors.New("no system audio")
	}
	var mu sync.Mutex
	d, err := NewSessionDiarizer(m, status, lang, &mu, SessionOptions{})
	if err != nil {
		return err
	}
	mu.Lock()
	d.SetSessionLocked(sess)
	for _, h := range hints {
		if h.Name != "" {
			d.hints = append(d.hints, Hint{T: h.T, Name: h.Name})
		} else if len(h.Candidates) > 0 {
			d.hints = append(d.hints, Hint{T: h.T, Candidates: append([]string(nil), h.Candidates...)})
		}
	}
	mu.Unlock()
	d.Feed(monitor, offset+float64(len(monitor))/16000)
	return d.Finish(dir)
}

// MonitorOffset estimates where a saved meeting's system-audio track starts
// on its lines' clock (seconds): the shift, within ±3 s, that best lines up
// the system-audio lines with the speech in the track. A recording's
// lines are stamped a little after their speech (by up to a second in
// older builds); diarizing with the right offset keeps the cuts where the
// voices change. 0 when there are no system-audio lines.
func MonitorOffset(segs []session.Segment, monitor []float32) float64 {
	const (
		hop     = 0.05 // seconds per activity frame
		rate    = 16000
		maxLag  = 3.0
		frameSz = int(hop * rate)
	)
	n := len(monitor) / frameSz
	if n == 0 {
		return 0
	}
	db := make([]float64, n)
	for i := range db {
		var e float64
		for _, x := range monitor[i*frameSz : (i+1)*frameSz] {
			e += float64(x) * float64(x)
		}
		db[i] = 10 * math.Log10(math.Max(e/float64(frameSz), 1e-12))
	}
	// Speech: well above the track's quiet floor (calls send silence
	// between talkers; other sources have a noise floor).
	sorted := append([]float64(nil), db...)
	sort.Float64s(sorted)
	thr := math.Max(sorted[len(sorted)/5]+15, -55)
	active := make([]bool, n)
	for i, v := range db {
		active[i] = v > thr
	}
	var spans [][2]float64
	for _, s := range segs {
		if s.Source == "monitor" && s.EndTime > s.StartTime && s.Status != session.StatusRemoved {
			spans = append(spans, [2]float64{s.StartTime, s.EndTime})
		}
	}
	if len(spans) == 0 {
		return 0
	}
	// Lines usually span a little less than their speech, so a range of
	// shifts scores the same: take the middle of the best range.
	var lags, scores []float64
	covered := make([]bool, n)
	for lag := -maxLag; lag <= maxLag+1e-9; lag += hop {
		for i := range covered {
			covered[i] = false
		}
		for _, sp := range spans {
			a := max(0, int(math.Round((sp[0]-lag)/hop)))
			b := min(n, int(math.Round((sp[1]-lag)/hop)))
			for i := a; i < b; i++ {
				covered[i] = true
			}
		}
		score := 0.0
		for i, c := range covered {
			if !c {
				continue
			}
			if active[i] {
				score++
			} else {
				score -= 0.5
			}
		}
		lags = append(lags, lag)
		scores = append(scores, score)
	}
	bestScore := math.Inf(-1)
	for _, sc := range scores {
		bestScore = math.Max(bestScore, sc)
	}
	var best []float64
	for i, sc := range scores {
		if sc >= bestScore-1e-9 {
			best = append(best, lags[i])
		}
	}
	return math.Round(best[len(best)/2]/hop) * hop
}
