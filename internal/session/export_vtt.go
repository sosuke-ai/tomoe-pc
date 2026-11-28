package session

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"
)

// VTTOptions shape ExportVTT's output.
type VTTOptions struct {
	// YourName names the user's own lines (their microphone, labelled
	// "You") instead of "You"; "" keeps "You".
	YourName string
	// Note starts the file with a NOTE block giving the title and start
	// time. Readers skip it.
	Note bool
}

// UnknownSpeaker names a line with no speaker in WebVTT: every cue gets a
// voice tag, since some readers (Mark's import) give a cue without one the
// previous cue's speaker.
const UnknownSpeaker = "Unknown speaker"

// ExportVTT writes the session as WebVTT to w: one cue per line of the
// transcript, in time order, its speaker in a voice tag, the way Teams
// writes its transcripts:
//
//	00:00:02.000 --> 00:00:04.200
//	<v Kai Moreno>Yes, Friday.</v>
//
// "&", "<" and ">" are written as entities in names and text, so no text
// can end a tag early or read as a cue timing ("-->"). A line's own line
// breaks are kept (empty ones dropped, as a blank line would end the cue).
func ExportVTT(sess *Session, w io.Writer, opts VTTOptions) error {
	var b strings.Builder
	b.WriteString("WEBVTT\n\n")
	if opts.Note {
		b.WriteString("NOTE\n")
		if title := oneLine(sess.Title); title != "" {
			fmt.Fprintf(&b, "Title: %s\n", escapeVTT(title))
		}
		if !sess.CreatedAt.IsZero() {
			fmt.Fprintf(&b, "Start: %s\n", sess.CreatedAt.Format(time.RFC3339))
		}
		b.WriteString("\n")
	}
	for _, seg := range vttSegments(sess.Segments) {
		start := max(seg.StartTime, 0)
		end := max(seg.EndTime, start)
		fmt.Fprintf(&b, "%s --> %s\n", vttTimestamp(start), vttTimestamp(end))
		fmt.Fprintf(&b, "<v %s>%s</v>\n\n", escapeVTT(SpeakerName(seg, opts.YourName)), vttText(seg.Text))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// SpeakerName is who said seg as an export shows it: yourName for the
// user's own lines still labelled "You", UnknownSpeaker for none, else the
// line's speaker, on one line.
func SpeakerName(seg Segment, yourName string) string {
	name := oneLine(seg.Speaker)
	if seg.Source == "mic" && name == "You" && oneLine(yourName) != "" {
		name = oneLine(yourName)
	}
	if name == "" {
		return UnknownSpeaker
	}
	return name
}

// vttSegments is the lines worth writing: some text, not withdrawn, in
// time order.
func vttSegments(segs []Segment) []Segment {
	var out []Segment
	for _, s := range segs {
		if s.Status != StatusRemoved && strings.TrimSpace(s.Text) != "" {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartTime < out[j].StartTime })
	return out
}

// vttText is a line's text as cue text: escaped, its line breaks kept,
// empty lines dropped.
func vttText(text string) string {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			lines = append(lines, escapeVTT(l))
		}
	}
	return strings.Join(lines, "\n")
}

// escapeVTT writes "&", "<" and ">" as entities.
func escapeVTT(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// oneLine is s with every run of white space as one space.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// vttTimestamp is seconds as hh:mm:ss.mmm.
func vttTimestamp(seconds float64) string {
	total := int64(math.Round(seconds * 1000))
	ms := total % 1000
	total /= 1000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", total/3600, (total%3600)/60, total%60, ms)
}
