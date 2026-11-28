// Package publish defines the public seam Tomoe exposes for sending a
// meeting's transcript to another service (a meeting-notes app, a team
// wiki, a CRM).
//
// Tomoe is local-first: nothing leaves the computer unless the user adds a
// publisher to config.toml ([[publish]]) and then either runs
// `tomoe session publish` or sets auto = true on it. With no publishers
// configured, nothing is sent anywhere.
//
// Tomoe ships one kind of publisher, "command" (internal/publish): it runs
// an executable for each push and talks to it in JSON over stdin and stdout
// (see Request and Response), so a publisher can be written in any
// language. External projects that embed Tomoe can instead implement
// Publisher in Go and register a Factory under a kind of their own (see
// Register); the user then selects it with kind = "<name>".
//
// The interface is deliberately narrow and callback-free: value types in,
// value types out. Fields may be added to the types over time; existing
// fields will not change meaning without a new Version.
package publish

import (
	"context"
	"time"
)

// Version is the version of Transcript, Receipt, Request and Response
// described here. A change that would break a publisher written for this
// version gets a new one.
const Version = 1

// Publisher sends a meeting's transcript to one service. Implementations
// must be safe for concurrent use: a meeting saved by the app and a push
// from the CLI may call one at once.
type Publisher interface {
	// Publish sends t. prev is what the last successful Publish of this
	// session to this publisher returned, or nil the first time: a
	// publisher that is sent a session again (renamed, re-transcribed,
	// speakers named) should update or replace its earlier copy rather
	// than add a second one. The returned Receipt names what the service
	// now holds; Tomoe keeps it and hands it back as prev next time.
	Publish(ctx context.Context, t Transcript, prev *Receipt) (Receipt, error)
}

// Unpublisher is implemented by publishers that can take back what they
// sent: Unpublish deletes what r names from the service. A publisher
// that can't is still a Publisher; Tomoe then just forgets the receipt.
type Unpublisher interface {
	Unpublish(ctx context.Context, r Receipt) error
}

// Transcript is one meeting as Tomoe hands it to a publisher.
type Transcript struct {
	// SessionID is Tomoe's id for the meeting (a UUID). It is stable
	// across re-transcribing, renaming and naming speakers, so it is the
	// natural idempotency key for a service that takes one.
	SessionID string `json:"session_id"`
	// Title is the meeting's name as Tomoe shows it: the user's own title,
	// else the calendar event's subject, else the window's or a default
	// one ("Teams Meeting 2026-11-06 10:02").
	Title     string    `json:"title"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
	// DurationSeconds is how long the recording ran.
	DurationSeconds float64 `json:"duration_seconds"`
	// Platform is the meeting app ("Teams", "Meet", "Zoom", ...), or "".
	Platform string `json:"platform,omitempty"`
	// Language is the ISO 639-1 code the meeting was transcribed in.
	Language string `json:"language,omitempty"`
	// CalendarTitle and TeamsTitle are the subjects of the calendar event
	// and the Teams transcript a companion app matched the meeting to,
	// when there are any. Title already prefers the calendar's.
	CalendarTitle string `json:"calendar_title,omitempty"`
	TeamsTitle    string `json:"teams_title,omitempty"`
	// Attendees are the people invited to the matched calendar event, when
	// known; not necessarily the people who spoke.
	Attendees []Person `json:"attendees,omitempty"`
	// Segments are the meeting's lines in time order. Lines with no text
	// are left out.
	Segments []Segment `json:"segments"`
	// Formats are the meeting rendered by Tomoe, ready to upload as they
	// are.
	Formats Formats `json:"formats,omitzero"`
}

// Formats are a transcript as files.
type Formats struct {
	// VTT is the transcript as WebVTT: a NOTE with the title and start,
	// then one cue per line, its speaker in a <v> voice tag.
	VTT string `json:"vtt,omitempty"`
}

// Person is someone connected to a meeting.
type Person struct {
	Name string `json:"name"`
}

// Segment is one transcribed line.
type Segment struct {
	// StartMS and EndMS are milliseconds from the start of the recording
	// (StartedAt).
	StartMS int64 `json:"start_ms"`
	EndMS   int64 `json:"end_ms"`
	// Speaker is the name the line is shown with: a person's name, the
	// user's own name ([output] your_name) or "You" for their microphone,
	// or a placeholder such as "Person 2" for someone not yet named.
	Speaker string `json:"speaker"`
	// You marks the user's own lines (their microphone), whatever Speaker
	// says.
	You  bool   `json:"you,omitempty"`
	Text string `json:"text"`
	// Language is the line's language when it differs from the meeting's.
	Language string `json:"language,omitempty"`
}

// Receipt is what a publisher made: enough for the user to find it and
// for the publisher to update or delete it later.
type Receipt struct {
	// ID is the service's id for what it holds now. Required.
	ID string `json:"id"`
	// URL opens it, when the service has one.
	URL string `json:"url,omitempty"`
	// Revision is the publisher's own note about what it sent (a content
	// hash, an idempotency key, a version). Tomoe doesn't read it; it
	// comes back in prev.
	Revision string `json:"revision,omitempty"`
	// Message is one line for the user ("updated the earlier copy").
	Message string `json:"message,omitempty"`

	// Set by Tomoe when it keeps the receipt; a publisher needn't.
	Publisher   string    `json:"publisher,omitempty"` // the [[publish]] entry's name
	SessionID   string    `json:"session_id,omitempty"`
	PublishedAt time.Time `json:"published_at,omitzero"`
	// Digest identifies the transcript sent (a SHA-256 of its JSON), so
	// Tomoe can tell whether the session changed since.
	Digest string `json:"digest,omitempty"`
}
