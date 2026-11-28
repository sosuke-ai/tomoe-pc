package calendar

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// Source is a calendar source plug-in: Tomoe asks it for one local day's
// events at a time (once a day, and again when a recording matches
// nothing), caches each answer under $XDG_STATE_HOME/tomoe/calendar/days,
// and matches recordings against what is cached, pooled with the ICS
// feeds. The built-in "command" kind runs an executable for each request
// (docs/calendar.md); an embedder can register its own kind with Register.
//
// Events returns req's day's events: every event that starts in
// [req.From, req.To). Tomoe applies the protocol's limits and checks to
// what it returns, as it does to an executable's answer. An error is
// logged, and the day is asked for again on the next occasion.
type Source interface {
	Events(ctx context.Context, req Request) ([]Event, error)
}

// SourceConfig is one [[calendar.plugin]] entry of config.toml, as Tomoe
// hands it to a SourceFactory. Sources use what applies to them and
// ignore the rest.
type SourceConfig struct {
	// Name is the entry's name: it names the source's cache folder and
	// its log lines.
	Name string
	// Command is the executable, for kind "command".
	Command string
	// Timeout bounds one request; Tomoe also cancels ctx then.
	Timeout time.Duration
	// Settings are the entry's own settings (settings = { ... }), with
	// ${VAR} and $(command) expanded.
	Settings map[string]any
	// Log is Tomoe's log, for a source's own progress lines (never an
	// event or a secret). Never nil.
	Log io.Writer
}

// SourceFactory makes a source.
type SourceFactory func(SourceConfig) (Source, error)

var (
	sourcesMu sync.Mutex
	sources   = map[string]SourceFactory{}
)

// Register makes a kind of source available under kind, for the user to
// pick ([[calendar.plugin]] kind = "<kind>"). Call it before Tomoe starts,
// typically from an init function. It panics if kind is empty or already
// registered.
func Register(kind string, f SourceFactory) {
	sourcesMu.Lock()
	defer sourcesMu.Unlock()
	if kind == "" || f == nil {
		panic(fmt.Sprintf("calendar: can't register source kind %q", kind))
	}
	if _, dup := sources[kind]; dup {
		panic(fmt.Sprintf("calendar: source kind %q registered twice", kind))
	}
	sources[kind] = f
}

// NewSource makes a source of the kind registered under kind.
func NewSource(kind string, c SourceConfig) (Source, error) {
	sourcesMu.Lock()
	f := sources[kind]
	sourcesMu.Unlock()
	if f == nil {
		return nil, fmt.Errorf("no calendar source kind %q (there are: %s)", kind, strings.Join(SourceKinds(), ", "))
	}
	return f(c)
}

// SourceKinds lists the registered kinds.
func SourceKinds() []string {
	sourcesMu.Lock()
	defer sourcesMu.Unlock()
	out := make([]string, 0, len(sources))
	for kind := range sources {
		out = append(out, kind)
	}
	sort.Strings(out)
	return out
}
