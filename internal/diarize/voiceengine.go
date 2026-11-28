package diarize

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	_ "github.com/sosuke-ai/tomoe-pc/internal/voices" // the built-in "local" engine
	"github.com/sosuke-ai/tomoe-pc/voiceid"
)

// Recognizing people by voice across meetings is an engine's job (package
// voiceid), and off unless the settings pick one
// (config.MeetingConfig.VoiceEngine). The diarizer tells a meeting's
// speakers apart and names them from the meeting itself either way.

// ErrVoiceRecognitionOff means no voice recognition engine is picked, so
// nothing is learnt from or named by voice.
var ErrVoiceRecognitionOff = errors.New("voice recognition is off ([meeting] voice_recognition)")

var (
	voiceEngineMu sync.Mutex
	voiceEngines  = map[[2]string]voiceid.Engine{} // by name and data directory
)

// VoiceEngine is the voice recognition engine m picks, with m's naming
// rules, or nil (and no error) when it picks none. There's one engine per
// name per process, so the app's edits and a meeting's learning go
// through the same one.
func VoiceEngine(m config.MeetingConfig) (voiceid.Engine, error) {
	name := m.VoiceEngine()
	if name == "" {
		return nil, nil
	}
	s := voiceid.Settings{
		DataDir:     config.DataDir(),
		SameName:    SameName,
		Threshold:   m.VoiceProfileThreshold,
		Margin:      m.VoiceProfileMargin,
		MinMeetings: m.VoiceProfileMinMeetings,
	}
	voiceEngineMu.Lock()
	defer voiceEngineMu.Unlock()
	key := [2]string{name, s.DataDir}
	if e := voiceEngines[key]; e != nil {
		if c, ok := e.(voiceid.Configurable); ok {
			c.Configure(s)
		}
		return e, nil
	}
	e, err := voiceid.New(name, s)
	if err != nil {
		return nil, err
	}
	voiceEngines[key] = e
	return e, nil
}

// recognizer is a voice recognition engine asked about one speaker
// model's fingerprints (nil engine: none, so it knows nobody).
type recognizer struct {
	engine voiceid.Engine
	model  string
}

func (r recognizer) on() bool { return r.engine != nil }

// suggest is the engine's suggestion for each voice; none if it fails.
func (r recognizer) suggest(vs map[int]voiceid.Voice) map[int]voiceid.Suggestion {
	if r.engine == nil || len(vs) == 0 {
		return nil
	}
	s, err := r.engine.Suggest(context.Background(), voiceid.Query{Model: r.model, Voices: vs})
	if err != nil {
		fmt.Printf("voice recognition: %v\n", err)
		return nil
	}
	return s
}

// match names the voices the engine is sure of (voiceid.Assign).
func (r recognizer) match(vs map[int]voiceid.Voice, taken func(name string) bool) map[int]voiceid.Match {
	return voiceid.Assign(r.suggest(vs), taken)
}

// knows reports whether the engine can recognize name's voice.
func (r recognizer) knows(name string) bool {
	if r.engine == nil || name == "" {
		return false
	}
	ok, err := r.engine.Knows(context.Background(), r.model, name)
	if err != nil {
		fmt.Printf("voice recognition: %v\n", err)
	}
	return ok
}
