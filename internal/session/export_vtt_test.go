package session

import (
	"bytes"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A cue read back from WebVTT the way Teams-style readers do (Mark's import
// among them): the timing line, then text lines up to a blank line; the
// speaker from the <v> tag, tags stripped, entities decoded.
type readCue struct {
	start, end float64 // seconds
	speaker    string
	text       string // lines joined with a space
}

var (
	rbTiming = regexp.MustCompile(`^((?:\d+:)?\d{2}:\d{2}\.\d{3})\s+-->\s+((?:\d+:)?\d{2}:\d{2}\.\d{3})`)
	rbVoice  = regexp.MustCompile(`<v(?:\.[^ >]*)?\s+([^>]*)>`)
	rbTag    = regexp.MustCompile(`</?[^>]+>`)
)

func rbSeconds(t *testing.T, ts string) float64 {
	t.Helper()
	parts := strings.Split(ts, ":")
	total := 0.0
	for _, p := range parts {
		v, err := strconv.ParseFloat(p, 64)
		if err != nil {
			t.Fatalf("bad timestamp %q", ts)
		}
		total = total*60 + v
	}
	return total
}

// readBackVTT parses vtt, failing the test where Mark's import would refuse
// the file: no WEBVTT header, or a line holding "-->" that isn't a timing.
func readBackVTT(t *testing.T, vtt string) []readCue {
	t.Helper()
	lines := strings.Split(vtt, "\n")
	if !strings.HasPrefix(lines[0], "WEBVTT") {
		t.Fatalf("no WEBVTT header: %q", lines[0])
	}
	var cues []readCue
	speaker := ""
	for i := 1; i < len(lines); i++ {
		m := rbTiming.FindStringSubmatch(strings.TrimSpace(lines[i]))
		if m == nil {
			if strings.Contains(lines[i], "-->") {
				t.Fatalf("line %d holds --> but is no cue timing: %q", i+1, lines[i])
			}
			continue
		}
		var text []string
		for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
			i++
			if v := rbVoice.FindStringSubmatch(lines[i]); v != nil {
				speaker = strings.TrimSpace(html.UnescapeString(v[1]))
			}
			if s := strings.TrimSpace(html.UnescapeString(rbTag.ReplaceAllString(lines[i], ""))); s != "" {
				text = append(text, s)
			}
		}
		cues = append(cues, readCue{rbSeconds(t, m[1]), rbSeconds(t, m[2]), speaker, strings.Join(text, " ")})
	}
	return cues
}

func vttOf(t *testing.T, sess *Session, opts VTTOptions) string {
	t.Helper()
	var buf bytes.Buffer
	if err := ExportVTT(sess, &buf, opts); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// A synthetic meeting: made-up people and lines.
func vttSession() *Session {
	return &Session{
		ID:        "s-vtt",
		Title:     "Planning <sync> & --> review",
		CreatedAt: time.Date(2026, 11, 13, 9, 30, 0, 0, time.UTC),
		Segments: []Segment{
			{ID: "3", Speaker: "Kai Moreno", Text: "Second\n\n  line   here", StartTime: 3725.0425, EndTime: 3726.5, Source: "monitor"},
			{ID: "1", Speaker: "You", Text: "Shall we start?", StartTime: 0.5, EndTime: 1.75, Source: "mic"},
			{ID: "2", Speaker: "Ana <Lima> & co", Text: "The release --> Friday, <b>maybe</b> & more.", StartTime: 2, EndTime: 4.2, Source: "monitor"},
			{ID: "4", Speaker: "", Text: "Who said this?", StartTime: 5, EndTime: 4, Source: "monitor"},
			{ID: "5", Speaker: "Kai Moreno", Text: "   ", StartTime: 6, EndTime: 7, Source: "monitor"},
			{ID: "6", Speaker: "Kai Moreno", Text: "withdrawn", StartTime: 8, EndTime: 9, Source: "monitor", Status: StatusRemoved},
		},
	}
}

func TestExportVTTRoundTrip(t *testing.T) {
	sess := vttSession()
	vtt := vttOf(t, sess, VTTOptions{YourName: "Robin Vale"})
	got := readBackVTT(t, vtt)
	want := []readCue{
		{0.5, 1.75, "Robin Vale", "Shall we start?"},
		{2, 4.2, "Ana <Lima> & co", "The release --> Friday, <b>maybe</b> & more."},
		{5, 5, UnknownSpeaker, "Who said this?"},
		{3725.043, 3726.5, "Kai Moreno", "Second line here"},
	}
	if len(got) != len(want) {
		t.Fatalf("read back %d cues, want %d:\n%s", len(got), len(want), vtt)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.speaker != w.speaker || g.text != w.text || fmt.Sprintf("%.3f %.3f", g.start, g.end) != fmt.Sprintf("%.3f %.3f", w.start, w.end) {
			t.Errorf("cue %d: got %+v, want %+v", i, g, w)
		}
	}
}

func TestExportVTTFormat(t *testing.T) {
	sess := vttSession()
	vtt := vttOf(t, sess, VTTOptions{Note: true})
	head := "WEBVTT\n\nNOTE\nTitle: Planning &lt;sync&gt; &amp; --&gt; review\nStart: 2026-11-13T09:30:00Z\n\n" +
		"00:00:00.500 --> 00:00:01.750\n<v You>Shall we start?</v>\n\n"
	if !strings.HasPrefix(vtt, head) {
		t.Errorf("start of the file:\n%s\nwant:\n%s", vtt, head)
	}
	for _, want := range []string{
		"<v Ana &lt;Lima&gt; &amp; co>The release --&gt; Friday, &lt;b&gt;maybe&lt;/b&gt; &amp; more.</v>\n",
		"01:02:05.043 --> 01:02:06.500\n<v Kai Moreno>Second\nline here</v>\n", // line breaks kept, empty line dropped
	} {
		if !strings.Contains(vtt, want) {
			t.Errorf("missing %q in:\n%s", want, vtt)
		}
	}
	// Without a name the user's lines stay "You"; with no NOTE the cues follow the header.
	if plain := vttOf(t, sess, VTTOptions{}); !strings.HasPrefix(plain, "WEBVTT\n\n00:00:00.500 --> ") {
		t.Errorf("without a NOTE:\n%s", plain)
	}
	// The NOTE holds no cue: it reads back as nothing.
	if cues := readBackVTT(t, vtt); len(cues) != 4 {
		t.Errorf("with a NOTE, %d cues read back", len(cues))
	}
}

func TestExportVTTEmpty(t *testing.T) {
	if got := vttOf(t, &Session{}, VTTOptions{Note: true}); got != "WEBVTT\n\nNOTE\n\n" {
		t.Errorf("empty session = %q", got)
	}
	if got := vttOf(t, &Session{Segments: []Segment{{Text: " "}}}, VTTOptions{}); got != "WEBVTT\n\n" {
		t.Errorf("blank lines only = %q", got)
	}
}

func TestSpeakerName(t *testing.T) {
	for _, c := range []struct {
		seg  Segment
		name string
		want string
	}{
		{Segment{Speaker: "You", Source: "mic"}, "Robin Vale", "Robin Vale"},
		{Segment{Speaker: "You", Source: "mic"}, "  ", "You"},
		{Segment{Speaker: "Robin", Source: "mic"}, "Robin Vale", "Robin"}, // renamed by the user: kept
		{Segment{Speaker: "You", Source: "monitor"}, "Robin Vale", "You"},
		{Segment{Speaker: " Kai\nMoreno "}, "", "Kai Moreno"},
		{Segment{}, "", UnknownSpeaker},
	} {
		if got := SpeakerName(c.seg, c.name); got != c.want {
			t.Errorf("SpeakerName(%+v, %q) = %q, want %q", c.seg, c.name, got, c.want)
		}
	}
}

// teamsStyleCues reads vtt by the rules of the Teams transcript import on
// branch feature/teams-import (ParseTeamsVTT): voice tag from the joined
// cue lines, tags replaced by spaces, entities left as they are.
func teamsStyleCues(vtt string) [][2]string {
	timing := regexp.MustCompile(`^\s*((?:\d+:)?\d{1,2}:\d{2}(?:[.,]\d{1,3})?)\s+-->\s+`)
	voice := regexp.MustCompile(`<v(?:\.[^\s>]*)?\s+([^>]*)>`)
	tag := regexp.MustCompile(`<[^>]*>`)
	lines := strings.Split(vtt, "\n")
	var out [][2]string
	for i := 1; i < len(lines); i++ {
		if !timing.MatchString(lines[i]) {
			continue
		}
		var text []string
		for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
			i++
			text = append(text, lines[i])
		}
		body := strings.Join(text, " ")
		if m := voice.FindStringSubmatch(body); m != nil {
			out = append(out, [2]string{strings.TrimSpace(m[1]), strings.Join(strings.Fields(tag.ReplaceAllString(body, " ")), " ")})
		}
	}
	return out
}

func TestExportVTTReadsBackTeamsStyle(t *testing.T) {
	vtt := vttOf(t, vttSession(), VTTOptions{YourName: "Robin Vale", Note: true})
	got := teamsStyleCues(vtt)
	want := [][2]string{
		{"Robin Vale", "Shall we start?"},
		{"Ana &lt;Lima&gt; &amp; co", "The release --&gt; Friday, &lt;b&gt;maybe&lt;/b&gt; &amp; more."}, // entities stay escaped there
		{UnknownSpeaker, "Who said this?"},
		{"Kai Moreno", "Second line here"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("Teams-style read:\n got %q\nwant %q", got, want)
	}
}
