package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestExpandValue covers the substitution syntax, which exists so a secret
// can stay out of a file that gets committed or synced.
func TestExpandValue(t *testing.T) {
	t.Setenv("TOMOE_TEST_KEY", "apikey_from_env")
	t.Setenv("TOMOE_TEST_EMPTY", "")

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"a plain value is untouched", "sk-literal-value", "sk-literal-value"},
		{"an environment variable", "${TOMOE_TEST_KEY}", "apikey_from_env"},
		{"embedded in a longer value", "Bearer ${TOMOE_TEST_KEY}!", "Bearer apikey_from_env!"},
		{"twice in one value", "${TOMOE_TEST_KEY}/${TOMOE_TEST_KEY}", "apikey_from_env/apikey_from_env"},
		{"an unset variable becomes empty", "${TOMOE_TEST_MISSING}", ""},
		{"a set-but-empty variable takes the fallback", "${TOMOE_TEST_EMPTY:-fallback}", "fallback"},
		{"an unset variable takes the fallback", "${TOMOE_TEST_MISSING:-jev-1.13.0}", "jev-1.13.0"},
		{"a set variable ignores the fallback", "${TOMOE_TEST_KEY:-unused}", "apikey_from_env"},
		{"a command", "$(printf hello)", "hello"},
		{"command output is trimmed", "$(printf 'spaced  \n')", "spaced"},
		{"a command inside a longer value", "prefix-$(printf mid)-suffix", "prefix-mid-suffix"},
		{"both kinds together", "$(printf one)/${TOMOE_TEST_KEY}", "one/apikey_from_env"},
		// A dollar that is not a reference must survive: passwords contain them.
		{"a bare dollar", "pa$$word", "pa$word"},
		{"an escaped reference stays literal", "$${NOT_A_VAR}", "${NOT_A_VAR}"},
		{"a dollar with no braces", "cost is $5", "cost is $5"},
		{"empty", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := expandValue(tt.raw, "config.test")
			if err != nil {
				t.Fatalf("expandValue(%q): %v", tt.raw, err)
			}
			if got != tt.want {
				t.Errorf("expandValue(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

// TestExpandValueReportsCommandFailure covers a command that does not work.
// Failing loudly beats yielding an empty credential that surfaces later as an
// authentication error.
func TestExpandValueReportsCommandFailure(t *testing.T) {
	_, err := expandValue("$(exit 3)", "config.transcription.hotwords_file")
	if err == nil {
		t.Fatal("a failing command expanded without error")
	}
	if !strings.Contains(err.Error(), "config.transcription.hotwords_file") {
		t.Errorf("error does not say which setting failed: %v", err)
	}
}

// TestExpandValueKeepsSecretsOutOfErrors covers the one thing this code must
// never do: a failure while resolving a credential must not quote it.
func TestExpandValueKeepsSecretsOutOfErrors(t *testing.T) {
	// The command prints a secret to stderr and then fails, which is exactly
	// what a confused credential helper does.
	// The command prints the secret (decoded, so the command's own text,
	// which an error may quote, doesn't hold it).
	_, err := expandValue("$(echo YXBpa2V5X3N1cGVyc2VjcmV0 | base64 -d >&2; echo YXBpa2V5X3N1cGVyc2VjcmV0 | base64 -d; exit 1)", "config.key")
	if err == nil {
		t.Fatal("expected a failure")
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Errorf("the error leaked the command's output: %v", err)
	}
}

// TestExpandConfigWalksTheWholeConfig covers expansion reaching nested
// structs and slices rather than a hand-picked list of fields.
func TestExpandConfigWalksTheWholeConfig(t *testing.T) {
	t.Setenv("TOMOE_TEST_HOME", "/home/imran")
	t.Setenv("TOMOE_TEST_KEY", "apikey_from_env")
	t.Setenv("TOMOE_TEST_DEVICE", "hw:0")

	cfg := &Config{
		Audio: AudioConfig{Device: "${TOMOE_TEST_DEVICE}"},
		Transcription: TranscriptionConfig{
			ModelPath:    "${TOMOE_TEST_HOME}/.local/share/tomoe/models",
			HotwordsFile: "$(printf /tmp/hotwords.txt)",
		},
		Multilingual: MultilingualConfig{
			Languages:   []string{"${TOMOE_TEST_MISSING:-en}", "bn"},
			DefaultLang: "${TOMOE_TEST_MISSING:-en}",
		},
	}

	expandConfig(cfg)

	checks := []struct{ got, want, where string }{
		{cfg.Audio.Device, "hw:0", "audio device"},
		{cfg.Transcription.ModelPath, "/home/imran/.local/share/tomoe/models", "model path"},
		{cfg.Transcription.HotwordsFile, "/tmp/hotwords.txt", "hotwords file (command)"},
		{cfg.Multilingual.Languages[0], "en", "languages[0] fallback"},
		{cfg.Multilingual.Languages[1], "bn", "languages[1] untouched"},
		{cfg.Multilingual.DefaultLang, "en", "default lang fallback"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.where, c.got, c.want)
		}
	}
}

// TestExpandConfigLeavesUntouchedValuesAlone covers the common case: nothing
// in the config uses expansion. Expansion must not mangle values that merely
// contain punctuation.
func TestExpandConfigLeavesUntouchedValuesAlone(t *testing.T) {
	cfg := DefaultConfig()
	// Add a couple of values that a user might have without $-expansion.
	cfg.Hotkey.Binding = "Super+Shift+S"
	cfg.Transcription.HotwordsFile = "/etc/tomoe/hotwords.txt"
	cfg.Multilingual.Languages = []string{"en", "bn"}

	before := *cfg
	beforeLangs := append([]string(nil), cfg.Multilingual.Languages...)

	expandConfig(cfg)

	if cfg.Hotkey.Binding != before.Hotkey.Binding {
		t.Errorf("hotkey binding changed: %q → %q", before.Hotkey.Binding, cfg.Hotkey.Binding)
	}
	if cfg.Transcription.HotwordsFile != before.Transcription.HotwordsFile {
		t.Errorf("hotwords file changed: %q → %q", before.Transcription.HotwordsFile, cfg.Transcription.HotwordsFile)
	}
	if !reflect.DeepEqual(cfg.Multilingual.Languages, beforeLangs) {
		t.Errorf("languages changed: %v → %v", beforeLangs, cfg.Multilingual.Languages)
	}
	// resolved must be empty when nothing was expanded.
	if len(cfg.resolved) != 0 {
		t.Errorf("resolved should be empty, got %d entries", len(cfg.resolved))
	}
}

// TestExpandConfigRecordsResolutions covers the resolved map: every value
// that changed gets a (path, expression, resolved) record so Save can
// unexpand it later.
func TestExpandConfigRecordsResolutions(t *testing.T) {
	t.Setenv("TOMOE_TEST_KEY", "apikey_from_env")

	cfg := &Config{
		Transcription: TranscriptionConfig{HotwordsFile: "${TOMOE_TEST_KEY}"},
	}
	expandConfig(cfg)
	if cfg.Transcription.HotwordsFile != "apikey_from_env" {
		t.Fatalf("hotwords_file = %q, want %q", cfg.Transcription.HotwordsFile, "apikey_from_env")
	}
	rv, ok := cfg.resolved["transcription.hotwords_file"]
	if !ok {
		t.Fatalf("no resolved entry for hotwords_file; keys: %v", keys(cfg.resolved))
	}
	if rv.expression != "${TOMOE_TEST_KEY}" {
		t.Errorf("expression = %q, want %q", rv.expression, "${TOMOE_TEST_KEY}")
	}
	if rv.resolved != "apikey_from_env" {
		t.Errorf("resolved = %q, want %q", rv.resolved, "apikey_from_env")
	}
}

// TestUnexpandForWriteRestoresSecrets covers the round-trip: values that
// were resolved from ${} / $() get their reference form back at write time,
// so Save never persists the resolved secret to disk.
func TestUnexpandForWriteRestoresSecrets(t *testing.T) {
	t.Setenv("TOMOE_TEST_KEY", "apikey_from_env")

	cfg := &Config{
		Transcription: TranscriptionConfig{HotwordsFile: "${TOMOE_TEST_KEY}"},
	}
	expandConfig(cfg)
	if cfg.Transcription.HotwordsFile != "apikey_from_env" {
		t.Fatalf("post-expand hotwords_file = %q", cfg.Transcription.HotwordsFile)
	}

	restore := cfg.unexpandForWrite()
	if cfg.Transcription.HotwordsFile != "${TOMOE_TEST_KEY}" {
		t.Errorf("during write, hotwords_file = %q, want %q", cfg.Transcription.HotwordsFile, "${TOMOE_TEST_KEY}")
	}
	restore()
	if cfg.Transcription.HotwordsFile != "apikey_from_env" {
		t.Errorf("after restore, hotwords_file = %q, want %q", cfg.Transcription.HotwordsFile, "apikey_from_env")
	}
}

// TestUnexpandForWriteLeavesEditedValuesAlone covers the case where the
// caller has changed a resolved value between Load and Save: that new value
// is what they want on disk, and it must NOT be reverted to the old
// reference.
func TestUnexpandForWriteLeavesEditedValuesAlone(t *testing.T) {
	t.Setenv("TOMOE_TEST_KEY", "apikey_from_env")

	cfg := &Config{
		Transcription: TranscriptionConfig{HotwordsFile: "${TOMOE_TEST_KEY}"},
	}
	expandConfig(cfg)
	// User replaced the resolved value with something new.
	cfg.Transcription.HotwordsFile = "/etc/tomoe/hotwords.txt"

	restore := cfg.unexpandForWrite()
	defer restore()

	if cfg.Transcription.HotwordsFile != "/etc/tomoe/hotwords.txt" {
		t.Errorf("edited value was reverted: %q", cfg.Transcription.HotwordsFile)
	}
}

// TestExpandValueTimesOut covers the timeout on a `$(...)` that hangs. The
// timeout is a load-bearing safety net: a locked keyring can otherwise block
// startup indefinitely.
func TestExpandValueTimesOut(t *testing.T) {
	saved := expandCommandTimeout
	expandCommandTimeout = 50 * time.Millisecond
	t.Cleanup(func() { expandCommandTimeout = saved })

	start := time.Now()
	_, err := expandValue("$(sleep 5)", "config.slow")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Errorf("error does not mention timeout: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Errorf("timeout did not fire promptly: took %s", elapsed)
	}
}

// TestFieldNamePrefersTomlTag verifies the tag lookup uses `toml` (the tomoe
// convention), not `mapstructure` (CodeEagle's convention).
func TestFieldNamePrefersTomlTag(t *testing.T) {
	type example struct {
		Named   string `toml:"named_via_toml"`
		Unnamed string
		Comma   string `toml:"comma_name,inline"`
	}
	tt := reflect.TypeOf(example{})
	if got := fieldName(tt.Field(0)); got != "named_via_toml" {
		t.Errorf("Named: got %q, want %q", got, "named_via_toml")
	}
	if got := fieldName(tt.Field(1)); got != "Unnamed" {
		t.Errorf("Unnamed: got %q, want %q", got, "Unnamed")
	}
	if got := fieldName(tt.Field(2)); got != "comma_name" {
		t.Errorf("Comma: got %q, want %q", got, "comma_name")
	}
}

// TestWalkStringsHandlesMaps covers the reflection walk for map values,
// which are not addressable in place and must be copied and set.
func TestWalkStringsHandlesMaps(t *testing.T) {
	type withMap struct {
		StringMap map[string]string `toml:"string_map"`
	}
	t.Setenv("TOMOE_TEST_MAP_VAL", "resolved")
	w := &withMap{StringMap: map[string]string{"key": "${TOMOE_TEST_MAP_VAL}"}}

	err := walkStrings(reflect.ValueOf(w), "root", func(path, value string) (string, error) {
		return expandValue(value, path)
	})
	if err != nil {
		t.Fatalf("walkStrings: %v", err)
	}
	if got := w.StringMap["key"]; got != "resolved" {
		t.Errorf("map value = %q, want %q", got, "resolved")
	}
}

func keys[K comparable, V any](m map[K]V) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestSettingsExpandAtHandOff: Load leaves settings = { ... } tables as
// written (no secret sits in the loaded config, or is saved back);
// ExpandedSettings gives the plug-in a copy with every string expanded,
// nested tables and arrays included, and $-free strings untouched.
func TestSettingsExpandAtHandOff(t *testing.T) {
	t.Setenv("TOMOE_TEST_AGENT", "agent-7")
	path := filepath.Join(t.TempDir(), "config.toml")
	body := `[[publish]]
name = "mark"
settings = { token = "$(printf secret)", price = "$$5" }

[[calendar.plugin]]
name = "work"
settings.parameters = { day = "{date}", who = "${TOMOE_TEST_AGENT}" }
settings.list = ["a", "${TOMOE_TEST_AGENT}", 3]
settings.count = 3

[calendar.plugin.settings.deep]
note = "plain {text} [kept]"
agent = "${TOMOE_TEST_AGENT}"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Publish[0].Settings["token"] != "$(printf secret)" {
		t.Errorf("Load expanded a settings value: %+v", cfg.Publish[0].Settings)
	}
	pub, err := cfg.Publish[0].ExpandedSettings()
	if err != nil || pub["token"] != "secret" || pub["price"] != "$5" {
		t.Errorf("publish settings handed over = %+v, %v", pub, err)
	}
	settings, err := cfg.Calendar.Plugins[0].ExpandedSettings()
	if err != nil {
		t.Fatal(err)
	}
	params, _ := settings["parameters"].(map[string]any)
	deep, _ := settings["deep"].(map[string]any)
	list, _ := settings["list"].([]any)
	if params["day"] != "{date}" || params["who"] != "agent-7" || deep["note"] != "plain {text} [kept]" || deep["agent"] != "agent-7" {
		t.Errorf("nested settings = %+v", settings)
	}
	if len(list) != 3 || list[0] != "a" || list[1] != "agent-7" || settings["count"] != int64(3) {
		t.Errorf("settings list/count = %+v, %v", list, settings["count"])
	}
	if orig := cfg.Calendar.Plugins[0].Settings["parameters"].(map[string]any); orig["who"] != "${TOMOE_TEST_AGENT}" {
		t.Errorf("handing over changed the loaded config: %+v", orig)
	}

	// Saved, the references go back as written.
	if err := Save(cfg, path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{"$(printf secret)", "${TOMOE_TEST_AGENT}"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("saved config lost %q:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "agent-7") {
		t.Errorf("saved config holds an expanded value:\n%s", data)
	}
}

// TestFailedExpansionIsNotFatal: a helper that fails or hangs never stops
// Load; the value stays unexpanded, the failure is kept under its key path
// for whatever uses it, and Save writes the reference back. Settings fail
// when handed over (or checked).
func TestFailedExpansionIsNotFatal(t *testing.T) {
	saved := expandCommandTimeout
	expandCommandTimeout = 200 * time.Millisecond
	t.Cleanup(func() { expandCommandTimeout = saved })
	path := filepath.Join(t.TempDir(), "config.toml")
	body := `[transcription]
hotwords_file = "$(exit 4)"

[calendar]
enabled = true

[calendar.jev]
enabled = true
api_key = "$(sleep 5)"

[calendar.participant_resolver]
enabled = true
url = "http://127.0.0.1:9/resolve"
auth_header = "Bearer $(exit 2)"

[[calendar.ical]]
name = "Personal"
url = "https://example.com/p.ics"

[[calendar.ical]]
name = "Work"
url = "$(exit 5)"

[[calendar.plugin]]
name = "work"
settings = { token = "$(pass-show-nonesuch work/token)", day = "{date}" }

[[calendar.plugin]]
name = "team"
settings = { token = "fine" }

[[publish]]
name = "mark"
settings = { pat = "$(exit 1)" }
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed over a helper: %v", err)
	}
	if cfg.Transcription.HotwordsFile != "$(exit 4)" || cfg.Calendar.ICal[1].URL != "$(exit 5)" {
		t.Errorf("failed values aren't left unexpanded: %q, %q", cfg.Transcription.HotwordsFile, cfg.Calendar.ICal[1].URL)
	}
	want := map[string]string{
		"transcription.hotwords_file":               "transcription.hotwords_file: $(exit 4) exited 4",
		"calendar.jev.api_key":                      "calendar.jev.api_key: $(sleep 5) timed out after 200ms",
		"calendar.participant_resolver.auth_header": "calendar.participant_resolver.auth_header: $(exit 2) exited 2",
		"calendar.ical[Work].url":                   "calendar.ical[Work].url: $(exit 5) exited 5",
	}
	check := func(want map[string]string) {
		t.Helper()
		got := cfg.Unresolved()
		if len(got) != len(want) {
			t.Errorf("unresolved = %v", got.Lines())
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("unresolved[%s] = %q, want %q", k, got[k], v)
			}
		}
	}
	check(want)
	// Each consumer sees only its own.
	if cfg.Calendar.ICal[0].Unresolved() != nil || cfg.Calendar.ICal[1].Unresolved() == nil {
		t.Error("ICS entries see the wrong failures")
	}
	if cfg.Calendar.Jev.Unresolved() == nil || cfg.Calendar.ParticipantResolver.Unresolved() == nil {
		t.Error("jev or the resolver don't see their failures")
	}

	// Settings fail where they are handed over, naming the key...
	if _, err := cfg.Calendar.Plugins[0].ExpandedSettings(); err == nil ||
		err.Error() != "calendar.plugin[work].settings.token: $(pass-show-nonesuch work/token) exited 127" {
		t.Errorf("work settings: %v", err)
	}
	if s, err := cfg.Calendar.Plugins[1].ExpandedSettings(); err != nil || s["token"] != "fine" {
		t.Errorf("team settings: %+v, %v", s, err)
	}
	// ...and CheckSettings lists them with the rest.
	cfg.CheckSettings()
	want["calendar.plugin[work].settings.token"] = "calendar.plugin[work].settings.token: $(pass-show-nonesuch work/token) exited 127"
	want["publish[mark].settings.pat"] = "publish[mark].settings.pat: $(exit 1) exited 1"
	check(want)
	if cfg.Calendar.Plugins[0].Unresolved() == nil || cfg.Calendar.Plugins[1].Unresolved() != nil || cfg.Publish[0].Unresolved() == nil {
		t.Error("plug-in entries see the wrong failures after CheckSettings")
	}

	// Saved, every reference is written back as it was.
	if err := Save(cfg, path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, ref := range []string{"$(exit 4)", "$(sleep 5)", "Bearer $(exit 2)", "$(exit 5)", "$(pass-show-nonesuch work/token)", "$(exit 1)"} {
		if !strings.Contains(string(data), ref) {
			t.Errorf("saved config lost %q:\n%s", ref, data)
		}
	}
	var log strings.Builder
	cfg.LogUnresolved(&log)
	if strings.Count(log.String(), "couldn't expand") != len(want) {
		t.Errorf("log:\n%s", log.String())
	}
}

func TestEntryPath(t *testing.T) {
	names := []string{"work", "", "dup", "dup", "a.b"}
	for i, want := range []string{"calendar.plugin[work]", "calendar.plugin[1]", "calendar.plugin[2]", "calendar.plugin[3]", "calendar.plugin[4]"} {
		if got := entryPath("calendar.plugin", names, i); got != want {
			t.Errorf("entryPath(%d) = %q, want %q", i, got, want)
		}
	}
}

// TestAsWrittenHidesExpandedValues: the copy shown outside the process
// (the app's frontend) carries the references as written, never what they
// fetched; one sent back and expanded is usable and saves as written.
func TestAsWrittenHidesExpandedValues(t *testing.T) {
	t.Setenv("TOMOE_TEST_SECRET", "s3cret-env")
	path := filepath.Join(t.TempDir(), "config.toml")
	body := `[transcription]
hotwords_file = "$(echo czNjcmV0 | base64 -d)"

[calendar]
enabled = true

[calendar.jev]
api_key = "${TOMOE_TEST_SECRET}"

[[calendar.ical]]
name = "Personal"
url = "https://example.com/$(echo czNjcmV0 | base64 -d).ics"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Transcription.HotwordsFile != "s3cret" || cfg.Calendar.Jev.APIKey != "s3cret-env" || cfg.Calendar.ICal[0].URL != "https://example.com/s3cret.ics" {
		t.Fatalf("not expanded for use: %+v", cfg.Calendar)
	}
	shown := cfg.AsWritten()
	data, _ := json.Marshal(shown)
	if strings.Contains(string(data), "s3cret") {
		t.Errorf("the shown config holds a fetched value:\n%s", data)
	}
	for _, ref := range []string{"$(echo czNjcmV0 | base64 -d)", "${TOMOE_TEST_SECRET}"} {
		if !strings.Contains(string(data), ref) {
			t.Errorf("the shown config lost %q", ref)
		}
	}
	if cfg.Transcription.HotwordsFile != "s3cret" {
		t.Error("AsWritten changed the config in use")
	}

	// Sent back (the settings page's Apply), expanded for use, saved as written.
	shown.Expand()
	if shown.Transcription.HotwordsFile != "s3cret" || shown.Calendar.Jev.APIKey != "s3cret-env" {
		t.Errorf("Expand: %q, %q", shown.Transcription.HotwordsFile, shown.Calendar.Jev.APIKey)
	}
	if err := Save(shown, path); err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(path)
	if strings.Contains(string(saved), "s3cret") || !strings.Contains(string(saved), "${TOMOE_TEST_SECRET}") {
		t.Errorf("saved:\n%s", saved)
	}

	// Nothing to hide: the copy is the config.
	def := DefaultConfig()
	if got := def.AsWritten(); !reflect.DeepEqual(got, def) {
		t.Errorf("AsWritten of the defaults differs:\n%+v\n%+v", got, def)
	}
}
