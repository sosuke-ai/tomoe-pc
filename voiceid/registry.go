package voiceid

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Settings are what Tomoe tells an engine when making it. Engines use
// what applies to them and ignore the rest.
type Settings struct {
	// DataDir is Tomoe's data directory (~/.local/share/tomoe), where an
	// engine may keep what it learns.
	DataDir string
	// SameName reports whether two names are one person's as Tomoe reads
	// them (a tile's name cut short, a misread letter).
	SameName func(a, b string) bool
	// Threshold, Margin and MinMeetings are the naming bar the user asked
	// for ([meeting] voice_profile_threshold, voice_profile_margin,
	// voice_profile_min_meetings); 0 leaves the engine's own.
	Threshold   float64
	Margin      float64
	MinMeetings int
}

// Factory makes an engine.
type Factory func(Settings) (Engine, error)

var (
	registryMu sync.Mutex
	registry   = map[string]Factory{}
)

// Off is the name that turns voice recognition off, besides "".
const Off = "none"

// Register makes an engine available under name, for the user to pick
// ([meeting] voice_recognition = "<name>"). Call it before Tomoe starts,
// typically from an init function. It panics if name is empty, "none",
// or already registered.
func Register(name string, f Factory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if name == "" || name == Off || f == nil {
		panic(fmt.Sprintf("voiceid: can't register engine %q", name))
	}
	if _, dup := registry[name]; dup {
		panic(fmt.Sprintf("voiceid: engine %q registered twice", name))
	}
	registry[name] = f
}

// New makes the engine registered under name.
func New(name string, s Settings) (Engine, error) {
	registryMu.Lock()
	f := registry[name]
	registryMu.Unlock()
	if f == nil {
		return nil, fmt.Errorf("no voice recognition engine %q (there are: %s)", name, strings.Join(Engines(), ", "))
	}
	return f(s)
}

// Engines lists the registered engines' names.
func Engines() []string {
	registryMu.Lock()
	defer registryMu.Unlock()
	out := make([]string, 0, len(registry))
	for name := range registry {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Registered reports whether an engine is registered under name.
func Registered(name string) bool {
	registryMu.Lock()
	defer registryMu.Unlock()
	return registry[name] != nil
}
