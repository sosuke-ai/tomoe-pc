package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A Microsoft Teams transcript downloaded as WebVTT (.vtt): one cue per
// caption, each with its start and end and the speaker in a voice tag:
//
//	00:05:10.880 --> 00:05:11.320
//	<v Ana Lima>Good morning.</v>
//
// Cue times are seconds from when transcription started, which the file
// doesn't record: ImportTeamsVTT finds it from what was said.

var (
	vttTiming = regexp.MustCompile(`^\s*((?:\d+:)?\d{1,2}:\d{2}(?:[.,]\d{1,3})?)\s+-->\s+((?:\d+:)?\d{1,2}:\d{2}(?:[.,]\d{1,3})?)`)
	vttVoice  = regexp.MustCompile(`<v(?:\.[^\s>]*)?\s+([^>]*)>`)
	vttTag    = regexp.MustCompile(`<[^>]*>`)
)

// maxVTTBytes bounds a transcript file: a long meeting's is a few hundred
// kilobytes.
const maxVTTBytes = 16 << 20

// ParseTeamsVTT reads a Teams WebVTT transcript into turns (Offset and End
// in seconds from the transcript's start). Cues without a speaker, or with
// an impossible time, are dropped; a cue's lines are joined.
func ParseTeamsVTT(r io.Reader) ([]TeamsTurn, error) {
	sc := bufio.NewScanner(io.LimitReader(r, maxVTTBytes+1))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	var lines []string
	size := 0
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		size += len(l) + 1
		lines = append(lines, l)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if size > maxVTTBytes {
		return nil, fmt.Errorf("transcript is over %d MB", maxVTTBytes>>20)
	}
	if len(lines) == 0 || !strings.HasPrefix(strings.TrimPrefix(lines[0], "\ufeff"), "WEBVTT") {
		return nil, errors.New("not a WebVTT file (no WEBVTT header)")
	}
	var turns []TeamsTurn
	for i := 1; i < len(lines); i++ {
		m := vttTiming.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		start, err1 := parseVTTTime(m[1])
		end, err2 := parseVTTTime(m[2])
		var text []string
		for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
			i++
			text = append(text, lines[i])
		}
		if err1 != nil || err2 != nil || start < 0 || start > maxTeamsSeconds {
			continue
		}
		body := strings.Join(text, " ")
		vm := vttVoice.FindStringSubmatch(body)
		if vm == nil {
			continue
		}
		// Tags come out first; then entities (&amp; &lt; &gt; ...) are
		// decoded, so "&lt;b&gt;" said aloud stays text, not a tag.
		speaker := cleanName(html.UnescapeString(vm[1]), maxTeamsSpeaker)
		said := html.UnescapeString(strings.Join(strings.Fields(vttTag.ReplaceAllString(body, " ")), " "))
		if speaker == "" {
			continue
		}
		if end <= start || end > maxTeamsSeconds {
			end = 0
		}
		turns = append(turns, TeamsTurn{Speaker: speaker, Offset: start, End: end, Text: said})
	}
	if len(turns) == 0 {
		return nil, errors.New("no captions with a speaker (expected <v Name> voice tags)")
	}
	if len(turns) > maxTeamsTurns {
		return nil, fmt.Errorf("transcript has over %d captions", maxTeamsTurns)
	}
	sortTurns(turns)
	return turns, nil
}

// parseVTTTime parses [hh:]mm:ss[.mmm] into seconds.
func parseVTTTime(s string) (float64, error) {
	s = strings.ReplaceAll(s, ",", ".")
	parts := strings.Split(s, ":")
	total := 0.0
	for i, p := range parts {
		v, err := strconv.ParseFloat(p, 64)
		if err != nil || v < 0 || (i > 0 && v >= 60) {
			return 0, fmt.Errorf("bad time %q", s)
		}
		total = total*60 + v
	}
	return total, nil
}

// minImportAnchors is how many three-word sequences said once in both the
// recording and the transcript must agree on where the transcript starts
// before it's taken as this meeting's: as for teams-align (MinAnchors).
const minImportAnchors = 20

// ErrTranscriptMismatch means a transcript's words don't line up with a
// session's: it's another meeting's, or covers none of the recording.
var ErrTranscriptMismatch = errors.New("the transcript's words don't line up with this recording")

// ImportTeamsVTT places a Teams transcript's turns on sess's clock and
// returns it as the session's TeamsTranscript (written by Tomoe). The
// transcript's start is found from what was said, at any offset from the
// recording's start (a transcript is often started minutes into a call,
// or a recording minutes into the meeting): every three-word sequence said
// once in both gives the difference between the two clocks, and most agree
// (see textShift). anchors is how many did.
func ImportTeamsVTT(sess *Session, turns []TeamsTurn, subject string) (tr *TeamsTranscript, anchors int, err error) {
	if len(turns) == 0 {
		return nil, 0, errors.New("no turns")
	}
	last := 0.0
	spans := make([]TeamsSpan, 0, len(turns))
	for i, t := range turns {
		end := t.End
		if end <= t.Offset {
			end = t.Offset + maxTeamsTurnSeconds
			for _, next := range turns[i+1:] {
				if next.Offset > t.Offset {
					end = math.Min(end, next.Offset)
					break
				}
			}
		}
		last = math.Max(last, end)
		spans = append(spans, TeamsSpan{Speaker: t.Speaker, Start: t.Offset, End: end, Text: t.Text})
	}
	shift, n := textShift(sess.Segments, spans, maxTeamsSeconds)
	if n < minImportAnchors {
		return nil, n, fmt.Errorf("%w (%d word sequences agree, %d needed)", ErrTranscriptMismatch, n, minImportAnchors)
	}
	// shift is what to add to transcript times to get session times, so the
	// transcript started shift seconds after the session did.
	start := sess.CreatedAt.Add(time.Duration(shift * float64(time.Second)))
	return &TeamsTranscript{
		Writer:  TeamsWriterTomoe,
		Source:  teamsSource,
		Subject: cleanName(subject, maxCalendarSubject),
		Start:   start,
		End:     start.Add(time.Duration(last * float64(time.Second))),
		Turns:   turns,
	}, n, nil
}

// ErrTeamsExists means a session already has a teams.json that importing
// would replace.
var ErrTeamsExists = errors.New("the session already has a Teams transcript")

// WriteTeamsTranscript saves t as session id's teams.json. It never
// replaces a companion app's file, and replaces one Tomoe imported only
// when replace is set.
func (s *Store) WriteTeamsTranscript(id string, t *TeamsTranscript, replace bool) error {
	if id == "" || id != filepath.Base(id) {
		return fmt.Errorf("bad session ID %q", id)
	}
	if t.Writer != TeamsWriterTomoe {
		return fmt.Errorf("only a transcript Tomoe imported can be written (writer %q)", t.Writer)
	}
	dir := filepath.Join(s.baseDir, id)
	path := filepath.Join(dir, teamsFileName)
	if b, err := os.ReadFile(path); err == nil {
		var prev struct {
			Writer string `json:"writer"`
		}
		_ = json.Unmarshal(b, &prev)
		if prev.Writer != TeamsWriterTomoe {
			return fmt.Errorf("%w from %q, which Tomoe never replaces", ErrTeamsExists, prev.Writer)
		}
		if !replace {
			return fmt.Errorf("%w (imported before; replace it to import again)", ErrTeamsExists)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".teams-*.json")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
