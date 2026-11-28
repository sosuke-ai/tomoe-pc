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
	// Settings are the publisher's own, passed through as written. Keep
	// secrets out of them: point to a file or an environment variable.
	Settings map[string]any `toml:"settings,omitempty"`
}
