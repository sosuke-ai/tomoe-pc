package config

// PublishConfig is one place Tomoe can send a meeting's transcript: a
// [[publish]] entry in config.toml (see package publish and
// docs/transcript-plugins.md). There are none by default, and nothing is
// sent anywhere unless the user adds one.
//
//	[[publish]]
//	name = "mark"   # runs the tomoe-mark that ships with Tomoe
//	auto = false
type PublishConfig struct {
	// Name is what the user pushes with (`tomoe session publish <id>
	// --to <name>`): letters, digits, '-' and '_'.
	Name string `toml:"name"`
	// Kind is the kind of publisher: "" or "command" runs Command; any
	// other is one an embedding project registered (publish.Register).
	Kind string `toml:"kind,omitempty"`
	// Command is the executable and its arguments. Tomoe passes the
	// transcript and Settings on its standard input, never as arguments.
	// Unset, Tomoe runs tomoe-<name> from the plugins folder beside its
	// own executable (where it ships its plug-ins), else from PATH.
	Command []string `toml:"command,omitempty"`
	// Auto pushes each meeting once it is saved. false (the default): only
	// when the user runs `tomoe session publish`.
	Auto bool `toml:"auto"`
	// TimeoutSeconds bounds one push (default 120).
	TimeoutSeconds int `toml:"timeout_seconds,omitempty"`
	// Settings are the publisher's own, passed through with ${VAR} and
	// $(command) expanded when handed over (ExpandedSettings), so a secret
	// can stay out of the file; the loaded config keeps them as written.
	Settings map[string]any `toml:"settings,omitempty"`

	// unresolved is why a value of this entry couldn't be expanded (see
	// Unresolved), or nil.
	unresolved error
	// keyPath is the entry's key path ("publish[mark]"), set by Load.
	keyPath string
}

// Unresolved is why one of the entry's values couldn't be expanded (see
// Config.Unresolved), or nil: then the publisher isn't used.
func (p PublishConfig) Unresolved() error { return p.unresolved }

// ExpandedSettings is the entry's settings with ${VAR} and $(command)
// expanded (see ExpandSettings), as the publisher gets them.
func (p PublishConfig) ExpandedSettings() (map[string]any, error) {
	path := p.keyPath
	if path == "" {
		path = "publish[" + p.Name + "]"
	}
	return ExpandSettings(p.Settings, path+".settings")
}
