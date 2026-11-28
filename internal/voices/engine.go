package voices

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/sosuke-ai/tomoe-pc/voiceid"
)

// EngineName is the name the built-in engine is registered under
// ([meeting] voice_recognition = "local").
const EngineName = "local"

func init() {
	voiceid.Register(EngineName, func(s voiceid.Settings) (voiceid.Engine, error) { return NewEngine(s), nil })
}

// Engine is Tomoe's built-in voice recognition engine (voiceid.Engine and
// voiceid.Directory): the voice profiles, one Store per speaker model
// (Path), kept on this computer. Safe for concurrent use.
type Engine struct {
	dataDir string
	same    func(a, b string) bool

	mu     sync.Mutex
	params Params
	stores map[string]*Store
}

// NewEngine is the engine over the profiles in s.DataDir, with s's naming
// rules (DefaultParams where s leaves them 0).
func NewEngine(s voiceid.Settings) *Engine {
	return &Engine{dataDir: s.DataDir, same: s.SameName, params: paramsFrom(s), stores: map[string]*Store{}}
}

// EngineOver is an engine whose profiles for model are s, and that has
// none for any other model.
func EngineOver(model string, s *Store) *Engine {
	return &Engine{same: s.same, params: s.params, stores: map[string]*Store{model: s}}
}

func paramsFrom(s voiceid.Settings) Params {
	p := DefaultParams()
	if s.Threshold > 0 {
		p.Threshold = s.Threshold
	}
	if s.Margin > 0 {
		p.Margin = s.Margin
	}
	if s.MinMeetings > 0 {
		p.MinMeetings = s.MinMeetings
	}
	return p
}

// Configure changes the naming rules (voiceid.Configurable).
func (e *Engine) Configure(s voiceid.Settings) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.params = paramsFrom(s)
	for _, st := range e.stores {
		st.SetParams(e.params)
	}
}

// Store is the profiles for a speaker model's fingerprints (another
// model's can't be compared), opened once: the app's edits and a
// meeting's learning go through the same one. Opening reads the file if
// there is one and writes nothing.
func (e *Engine) Store(model string) (*Store, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s := e.stores[model]; s != nil {
		return s, nil
	}
	if model == "" {
		return nil, fmt.Errorf("no speaker model named")
	}
	if e.dataDir == "" {
		return nil, fmt.Errorf("no voice profiles for speaker model %q", model)
	}
	s, err := Open(Path(e.dataDir, model), e.same, e.params)
	if err != nil {
		return nil, err
	}
	e.stores[model] = s
	return s, nil
}

// Suggest is Store.Suggest on the model's profiles.
func (e *Engine) Suggest(_ context.Context, q voiceid.Query) (map[int]voiceid.Suggestion, error) {
	s, err := e.Store(q.Model)
	if err != nil {
		return nil, err
	}
	return s.Suggest(q.Voices), nil
}

// Knows is Store.Knows on the model's profiles.
func (e *Engine) Knows(_ context.Context, model, name string) (bool, error) {
	s, err := e.Store(model)
	if err != nil {
		return false, err
	}
	return s.Knows(name), nil
}

// Learn records a meeting in the model's profiles: first the voices the
// user said aren't whom a profile named (Store.Reject), then the names the
// user gave (Store.Unforget), then the meeting's voices (Store.Learn).
func (e *Engine) Learn(_ context.Context, m voiceid.Meeting) ([]string, error) {
	s, err := e.Store(m.Model)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, r := range m.NotThem {
		if err := s.Reject(r.Profile, m.Session, m.At, r.Voice); err != nil {
			errs = append(errs, fmt.Errorf("couldn't record a wrong voice name: %w", err))
		}
	}
	for _, n := range m.Named {
		_ = s.Unforget(n)
	}
	names, err := s.Learn(m.Session, m.At, m.Heard)
	if err != nil {
		errs = append(errs, fmt.Errorf("couldn't save voice profiles: %w", err))
	}
	return names, errors.Join(errs...)
}

// People lists the model's profiles (voiceid.Directory).
func (e *Engine) People(_ context.Context, model string) ([]voiceid.Person, error) {
	s, err := e.Store(model)
	if err != nil {
		return nil, err
	}
	var out []voiceid.Person
	for _, p := range s.Profiles() {
		out = append(out, voiceid.Person{ID: p.ID, Name: p.Name, Meetings: len(p.Meetings), Fingerprints: p.Voice().N, LastHeard: p.LastHeard(), InUse: s.InUse(&p)})
	}
	return out, nil
}

// Rename is Store.Rename (voiceid.Directory).
func (e *Engine) Rename(_ context.Context, model, id, name string) error {
	s, err := e.Store(model)
	if err != nil {
		return err
	}
	return s.Rename(id, name)
}

// Merge is Store.Merge (voiceid.Directory).
func (e *Engine) Merge(_ context.Context, model, into, from string) error {
	s, err := e.Store(model)
	if err != nil {
		return err
	}
	return s.Merge(into, from)
}

// Forget is Store.Forget (voiceid.Directory).
func (e *Engine) Forget(_ context.Context, model, id string) error {
	s, err := e.Store(model)
	if err != nil {
		return err
	}
	return s.Forget(id)
}
