package calendar

import (
	"testing"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
)

func TestScoreStartAlignment(t *testing.T) {
	base := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	window := 15 * time.Minute

	tests := []struct {
		name           string
		candidateStart time.Time
		sessionStart   time.Time
		wantAtLeast    int
		wantAtMost     int
	}{
		{"exact", base, base, 30, 30},
		{"1min lag", base, base.Add(time.Minute), 30, 30},
		{"2min lag is still full", base, base.Add(2 * time.Minute), 30, 30},
		{"8.5min lag = midpoint of the falloff", base, base.Add(8*time.Minute + 30*time.Second), 14, 16},
		{"14min lag", base, base.Add(14 * time.Minute), 0, 5},
		{"16min lag (outside window)", base, base.Add(16 * time.Minute), 0, 0},
		{"session started earlier", base, base.Add(-5 * time.Minute), 15, 25},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scoreStartAlignment(tt.candidateStart, tt.sessionStart, window)
			if got < tt.wantAtLeast || got > tt.wantAtMost {
				t.Errorf("score = %d, want in [%d, %d]", got, tt.wantAtLeast, tt.wantAtMost)
			}
		})
	}
}

func TestScoreURL(t *testing.T) {
	ev := calendar.Event{MeetingURL: "https://meet.google.com/abc-defg-hij"}

	if got := scoreURL(ev, ""); got != 0 {
		t.Errorf("empty session URL → %d, want 0", got)
	}
	if got := scoreURL(calendar.Event{}, "https://meet.google.com/abc-defg-hij"); got != 0 {
		t.Errorf("empty event URL → %d, want 0", got)
	}
	if got := scoreURL(ev, "https://meet.google.com/abc-defg-hij"); got != 20 {
		t.Errorf("exact match → %d, want 20", got)
	}
	if got := scoreURL(ev, "https://different.url/x"); got != 0 {
		t.Errorf("no match → %d, want 0", got)
	}
}

func TestScorePlatformHint(t *testing.T) {
	tests := []struct {
		platform  string
		eventURL  string
		wantScore int
	}{
		{"Meet", "https://meet.google.com/x", 10},
		{"Teams", "https://teams.microsoft.com/l/meetup-join/y", 10},
		{"Zoom", "https://us02web.zoom.us/j/123", 10},
		{"", "https://meet.google.com/x", 0},
		{"Meet", "", 0},
		{"Zoom", "https://meet.google.com/x", 0}, // mismatch
		{"Unknown", "https://x", 0},
	}
	for _, tt := range tests {
		got := scorePlatformHint(calendar.Event{MeetingURL: tt.eventURL}, tt.platform)
		if got != tt.wantScore {
			t.Errorf("platform=%q eventURL=%q → %d, want %d", tt.platform, tt.eventURL, got, tt.wantScore)
		}
	}
}

func TestScoreTotal(t *testing.T) {
	cfg := scoringConfig{startWindow: 15 * time.Minute}
	base := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	ev := calendar.Event{
		StartTime:  base,
		EndTime:    base.Add(30 * time.Minute),
		MeetingURL: "https://meet.google.com/abc",
	}
	in := calendar.MatchInput{
		StartTime:  base.Add(2 * time.Minute),
		Platform:   "Meet",
		MeetingURL: "https://meet.google.com/abc",
	}
	got := score(ev, in, cfg)
	// Time alignment ≈ 26, URL 20, platform 10 → ~56
	if got < 50 || got > 60 {
		t.Errorf("total = %d, want ~56 (50-60)", got)
	}
}

func TestDecideNeedsAMargin(t *testing.T) {
	base := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	long := calendar.Event{StartTime: base, EndTime: base.Add(8 * time.Hour)}
	short := calendar.Event{StartTime: base, EndTime: base.Add(30 * time.Minute)}

	// A tie is never broken arbitrarily (not even by length).
	if best := decide([]scoredEvent{{event: long, total: 50}, {event: short, total: 50}}, 40); best != nil {
		t.Errorf("a tie picked %+v", best)
	}
	// Nine ahead isn't enough; ten is.
	if best := decide([]scoredEvent{{total: 49}, {total: 40}}, 40); best != nil {
		t.Errorf("a 9-point lead picked %+v", best)
	}
	best := decide([]scoredEvent{{total: 30}, {total: 50, provider: "top"}, {total: 40}}, 40)
	if best == nil || best.provider != "top" || best.lead != 10 {
		t.Errorf("decide = %+v, want top leading by 10", best)
	}
	// The top one must still clear the threshold.
	if best := decide([]scoredEvent{{total: 39}, {total: 0}}, 40); best != nil {
		t.Errorf("below the threshold picked %+v", best)
	}
}

func TestCandidateWindowUnbounded(t *testing.T) {
	start := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	from, to := candidateWindow(start, 15*time.Minute, false)
	if from != start.Add(-longestMeeting) {
		t.Errorf("from = %v, want %v (meetings already under way)", from, start.Add(-longestMeeting))
	}
	if !to.After(start.Add(2 * time.Hour)) {
		t.Errorf("to should be well past session start when unbounded; got %v", to)
	}
}

func TestCandidateWindowBounded(t *testing.T) {
	start := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	_, to := candidateWindow(start, 15*time.Minute, true)
	if to.Sub(start) > 3*time.Hour {
		t.Errorf("bounded window should be tighter; to = %v", to)
	}
}
