package publish

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// Config is one [[publish]] entry of config.toml, as Tomoe hands it to a
// Factory. Publishers use what applies to them and ignore the rest.
type Config struct {
	// Name is the entry's name, which the user pushes with
	// (`tomoe session publish <id> --to <name>`).
	Name string
	// Command is the executable and its arguments, for kind "command".
	Command []string
	// Timeout bounds one push; 0 leaves the publisher's own.
	Timeout time.Duration
	// Settings are the entry's own settings (settings = { ... }), passed
	// through as written.
	Settings map[string]any
	// Log is Tomoe's log, for a publisher's own progress lines (never a
	// transcript or a secret). Never nil.
	Log io.Writer
}

// Factory makes a publisher.
type Factory func(Config) (Publisher, error)

var (
	registryMu sync.Mutex
	registry   = map[string]Factory{}
)

// Register makes a kind of publisher available under kind, for the user
// to pick ([[publish]] kind = "<kind>"). Call it before Tomoe starts,
// typically from an init function. It panics if kind is empty or already
// registered.
func Register(kind string, f Factory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if kind == "" || f == nil {
		panic(fmt.Sprintf("publish: can't register kind %q", kind))
	}
	if _, dup := registry[kind]; dup {
		panic(fmt.Sprintf("publish: kind %q registered twice", kind))
	}
	registry[kind] = f
}

// New makes a publisher of the kind registered under kind.
func New(kind string, c Config) (Publisher, error) {
	registryMu.Lock()
	f := registry[kind]
	registryMu.Unlock()
	if f == nil {
		return nil, fmt.Errorf("no publisher kind %q (there are: %s)", kind, strings.Join(Kinds(), ", "))
	}
	return f(c)
}

// Kinds lists the registered kinds.
func Kinds() []string {
	registryMu.Lock()
	defer registryMu.Unlock()
	out := make([]string, 0, len(registry))
	for kind := range registry {
		out = append(out, kind)
	}
	sort.Strings(out)
	return out
}
