package diarize

import (
	"math"
	"testing"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

// talkTrack is 60 s of system audio, digital silence between bursts of
// "speech" (a tone) at the given spans (seconds).
func talkTrack(spans [][2]float64) []float32 {
	x := make([]float32, 60*16000)
	for _, sp := range spans {
		for i := int(sp[0] * 16000); i < int(sp[1]*16000) && i < len(x); i++ {
			x[i] = float32(0.3 * math.Sin(float64(i)*0.05))
		}
	}
	return x
}

func TestMonitorOffset(t *testing.T) {
	speech := [][2]float64{{2, 6}, {9, 10.5}, {14, 21}, {25, 26}, {30, 38}, {41, 44}, {50, 57}}
	monitor := talkTrack(speech)
	for _, lag := range []float64{0, 0.9, -1.5, 2.2} {
		var segs []session.Segment
		for _, sp := range speech {
			// Lines trim a little speech at each end, as the VAD does.
			segs = append(segs, session.Segment{Source: "monitor", StartTime: sp[0] + 0.2 + lag, EndTime: sp[1] - 0.1 + lag})
		}
		segs = append(segs, session.Segment{Source: "mic", StartTime: 7, EndTime: 8}) // ignored
		if got := MonitorOffset(segs, monitor); math.Abs(got-lag) > 0.1 {
			t.Errorf("lag %v: got %v", lag, got)
		}
	}
	if got := MonitorOffset(nil, monitor); got != 0 {
		t.Errorf("no lines: %v", got)
	}
	if got := MonitorOffset([]session.Segment{{Source: "monitor", StartTime: 1, EndTime: 2}}, nil); got != 0 {
		t.Errorf("no audio: %v", got)
	}
}

func TestDiarizeSavedNeedsTheSetting(t *testing.T) {
	m := config.DefaultConfig().Meeting
	m.DiarizeDuringMeeting = false
	if err := DiarizeSaved(m, nil, "en", t.TempDir(), &session.Session{}, make([]float32, 16000), 0, nil); err != ErrDiarizeDuringMeetingOff {
		t.Errorf("got %v, want ErrDiarizeDuringMeetingOff", err)
	}
}
