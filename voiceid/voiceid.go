// Package voiceid defines the public seam Tomoe exposes for recognizing
// people by voice across meetings.
//
// Tomoe tells a meeting's speakers apart (diarization) and names them from
// what the meeting itself shows -- the meeting window's lit tiles, the
// names the user gives, the meeting's own Teams transcript -- with no
// engine at all. An Engine adds what no single meeting can: it keeps what
// people's voices sound like, learnt from earlier meetings, and suggests
// who a voice is when the meeting can't say (a meeting room, a phone, a
// call with no window to read).
//
// Voice recognition is off unless the user picks an engine
// ([meeting] voice_recognition in config.toml). Tomoe ships one, "local"
// (internal/voices: voice profiles kept on this computer, fingerprints
// only). External projects that embed Tomoe can supply their own by
// implementing Engine and registering a Factory under a name (see
// Register); the user then selects it by that name.
//
// The interface is deliberately narrow and callback-free, so that an
// engine could also live in another process: value types in, value types
// out. Fields may be added to the types over time; existing fields will
// not change meaning without a major version bump.
package voiceid

import (
	"context"
	"sort"
	"time"
)

// Engine recognizes people by voice across meetings. Implementations must
// be safe for concurrent use: a meeting being recorded, the app's Voices
// page and the CLI may call one at once.
//
// Fingerprints come from a speaker model (Query.Model, Meeting.Model);
// fingerprints from different models can't be compared, so an engine keeps
// what it learns per model.
type Engine interface {
	// Suggest says whose each voice (by the caller's key) most likely is,
	// among the people the engine can recognize, and how alike; Sure
	// marks the suggestions the engine would name the voice by. Voices
	// it can't place at all are left out. Tomoe calls it each time a
	// meeting's speakers are reclustered (every few seconds while
	// recording), so it should be quick. An error is logged and treated
	// as no suggestions.
	Suggest(ctx context.Context, q Query) (map[int]Suggestion, error)

	// Knows reports whether the engine can recognize name's voice. Tomoe
	// asks before trusting a voice over the meeting window's name: a voice
	// overrules the window only when the window's person is known to
	// sound different.
	Knows(ctx context.Context, model, name string) (bool, error)

	// Learn records what a finished meeting established: each name the
	// meeting itself gave a voice to, the voices the user said aren't
	// whom the engine suggested, and the names the user gave. Learning a
	// meeting again replaces what it taught before. Returns the names
	// learnt.
	Learn(ctx context.Context, m Meeting) ([]string, error)
}

// Directory is optional: an Engine that keeps a list of the people it
// knows implements it so the user can see and correct them (the app's
// Voices page, `tomoe voices list`).
type Directory interface {
	// People lists the people the engine knows for a speaker model, most
	// recently heard first.
	People(ctx context.Context, model string) ([]Person, error)
	// Rename gives a person a new name; the old one still finds them.
	Rename(ctx context.Context, model, id, name string) error
	// Merge folds person from into person into: one person under two
	// names.
	Merge(ctx context.Context, model, into, from string) error
	// Forget deletes a person, who isn't learnt again under their names.
	Forget(ctx context.Context, model, id string) error
}

// Configurable is optional: an Engine that implements it is given the
// settings again when the user changes them, instead of being made anew.
type Configurable interface {
	Configure(s Settings)
}

// Query is a meeting's voices to place.
type Query struct {
	// Model is the speaker model the fingerprints are from.
	Model string `json:"model"`
	// Voices are the meeting's speakers' voices, by the caller's key.
	Voices map[int]Voice `json:"voices"`
}

// Match is a voice named as a person.
type Match struct {
	Name string `json:"name"`
	// Profile is the engine's ID for the person.
	Profile string `json:"profile"`
	// Similarity is how alike the voice and the person's are, on the
	// engine's own scale (the local engine: cosine similarity of
	// fingerprint centroids, -1 to 1); Tomoe shows it and compares it
	// only with the engine's other suggestions.
	Similarity float64 `json:"similarity"`
}

// Suggestion is the person a voice is most like.
type Suggestion struct {
	Match
	// Sure: the engine would name the voice as this person (for the local
	// engine: alike enough, and clearly more than to anyone else).
	Sure bool `json:"sure"`
}

// Meeting is what one finished meeting teaches.
type Meeting struct {
	// Model is the speaker model the fingerprints are from.
	Model   string    `json:"model"`
	Session string    `json:"session"`
	At      time.Time `json:"at"`
	// Heard are the voices the meeting itself put a name to.
	Heard []Learned `json:"heard,omitempty"`
	// NotThem are voices the engine named that the user said are someone
	// else.
	NotThem []NotThem `json:"not_them,omitempty"`
	// Named are names the user gave speakers: they mean them, so an
	// engine that lets the user forget a name should learn it again.
	Named []string `json:"named,omitempty"`
}

// Learned is one name's voice in a meeting.
type Learned struct {
	Name string `json:"name"`
	// Source is how the meeting knew the name: FromTile, FromNamed or
	// FromTeams.
	Source string `json:"source"`
	Voice  Voice  `json:"voice"`
	// Clip is a stretch of the meeting's recording in which the voice is
	// heard, to play it back.
	Clip Clip `json:"clip"`
}

// Where a meeting got a voice's name.
const (
	FromTile  = "tile"  // the person's own tile was lit in the meeting window
	FromNamed = "named" // the user named the speaker
	FromTeams = "teams" // the meeting's Teams transcript named the speaker
)

// NotThem is a voice the user said isn't the person the engine named.
type NotThem struct {
	Profile string `json:"profile"`
	Voice   Voice  `json:"voice"`
}

// Clip is a stretch of a meeting's recording, in session time (seconds).
type Clip struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// Person is someone an engine knows (see Directory).
type Person struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Meetings     int       `json:"meetings"`
	Fingerprints int       `json:"fingerprints"`
	LastHeard    time.Time `json:"last_heard"`
	// InUse: the engine names voices as this person (the local engine
	// waits until a person has been heard in a few meetings).
	InUse bool `json:"in_use"`
}

// Assign names voices from suggestions: each voice the engine is sure of
// gets its person, one voice per person (the likest wins), and never a
// name taken says is already someone else's in the meeting (taken may be
// nil).
func Assign(s map[int]Suggestion, taken func(name string) bool) map[int]Match {
	keys := make([]int, 0, len(s))
	for k, sg := range s {
		if sg.Sure {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := s[keys[i]], s[keys[j]]
		if a.Similarity != b.Similarity {
			return a.Similarity > b.Similarity
		}
		return keys[i] < keys[j]
	})
	out := map[int]Match{}
	used := map[string]bool{}
	for _, k := range keys {
		m := s[k].Match
		if used[m.Profile] || (taken != nil && taken(m.Name)) {
			continue
		}
		used[m.Profile] = true
		out[k] = m
	}
	return out
}
