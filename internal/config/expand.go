// expand.go implements $-expansion for TOML config values.
//
// Adapted from CodeEagle's internal/config/expand.go
// (github.com/imyousuf/CodeEagle, Apache-2.0).
// Rewired for pelletier/go-toml `toml` struct tags in place of
// mapstructure tags. Original behavior preserved.

package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

// expandCommandTimeout bounds one `$(...)` substitution. A keyring lookup can
// block on a locked keychain, and a hang with no explanation is worse than a
// clear failure; every Load runs the commands, so it is kept short.
//
// A var, not a const, so tests can shorten it. Do not mutate at runtime.
var expandCommandTimeout = 10 * time.Second

// Expansion syntax recognized in configuration values.
//
//	${NAME}             the environment variable NAME, empty if unset
//	${NAME:-fallback}   the environment variable NAME, or fallback if unset
//	$(command)          the trimmed standard output of command
//	$$                  a literal dollar sign
//
// This keeps credentials out of the config file without giving every setting
// its own bespoke `_env` and `_command` companions. A key can be read from the
// environment a wrapper script set up, or straight out of the system keyring:
//
//	jev_api_key = '${JEV_API_KEY}'
//	jev_api_key = '$(pass show tomoe/jev-api-key)'
//
// Running a command named in a config file is a real capability, and an
// intentional one: the file belongs to the person running the tool, and this
// is the same bargain git credential helpers and Docker's credential store
// make. Nothing runs unless they wrote a `$(...)` themselves.
var (
	// envPattern matches ${NAME} and ${NAME:-fallback}.
	envPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)
	// cmdPattern matches $(command). Commands do not nest.
	cmdPattern = regexp.MustCompile(`\$\(([^)]+)\)`)
	// escapedDollar stands in for $$ while expanding, so that a literal
	// dollar cannot be re-read as the start of a reference.
	escapedDollar = "\x00tomoe-dollar\x00"
)

// expandValue resolves the references in one configuration value.
//
// The expanded text is never included in an error, because the whole point of
// the syntax is to carry secrets.
func expandValue(raw, where string) (string, error) {
	if !strings.Contains(raw, "$") {
		return raw, nil
	}
	out := strings.ReplaceAll(raw, "$$", escapedDollar)

	var failure error
	out = cmdPattern.ReplaceAllStringFunc(out, func(match string) string {
		if failure != nil {
			return ""
		}
		command := cmdPattern.FindStringSubmatch(match)[1]
		value, err := runExpansion(command)
		if err != nil {
			failure = fmt.Errorf("%s: $(%s) %w", where, shorten(command), err)
			return ""
		}
		return value
	})
	if failure != nil {
		return "", failure
	}

	out = envPattern.ReplaceAllStringFunc(out, func(match string) string {
		parts := envPattern.FindStringSubmatch(match)
		name, fallback := parts[1], parts[2]
		if value, ok := os.LookupEnv(name); ok && value != "" {
			return value
		}
		return fallback
	})

	return strings.ReplaceAll(out, escapedDollar, "$"), nil
}

// runExpansion executes a command and returns its trimmed output.
func runExpansion(command string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), expandCommandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	// Discarded deliberately: a failing credential helper often prints the
	// thing it was asked to fetch, and an error message is the last place it
	// should end up.
	cmd.Stderr = nil
	// WaitDelay bounds how long Wait() waits AFTER the context is cancelled
	// for the process to exit before force-closing pipes and returning.
	// Without this a child that ignores SIGKILL (or keeps its output pipe
	// open through a grandchild) can pin the load path past the timeout.
	cmd.WaitDelay = time.Second

	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("timed out after %s", expandCommandTimeout)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return "", fmt.Errorf("exited %d", exit.ExitCode())
		}
		return "", fmt.Errorf("failed: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// shorten is a command as an error quotes it: what the user wrote (never
// what it printed), cut to 60 runes.
func shorten(command string) string {
	command = strings.Join(strings.Fields(command), " ")
	if r := []rune(command); len(r) > 60 {
		return string(r[:59]) + "…"
	}
	return command
}

// expandConfig walks a configuration and expands every string it holds,
// except the plug-ins' settings = { ... } tables: those are expanded only
// when handed to their plug-in (ExpandedSettings), so the secrets in them
// never sit in the loaded config (which the app's frontend is shown).
//
// Applied after loading rather than to the file's text, so a value is expanded
// exactly once and wherever it came from — file, environment or flag.
//
// A reference that can't be expanded (a helper that fails or times out)
// never fails the whole config: the value stays unexpanded in memory (and so
// is saved as written), and the failure is recorded under its key path (see
// Config.Unresolved). Only whatever uses that key refuses to (see the
// Unresolved methods of the entries).
func expandConfig(cfg *Config) {
	cfg.resolved = make(map[string]resolvedValue)
	cfg.unresolved = Unresolved{}
	_ = walkStrings(reflect.ValueOf(cfg), "", func(path, value string) (string, error) {
		out, err := expandValue(value, path)
		if err != nil {
			cfg.unresolved[path] = err.Error()
			out = value
		}
		if out != value {
			cfg.resolved[path] = resolvedValue{expression: value, resolved: out}
		}
		return out, nil
	})
	cfg.shareUnresolved()
}

// Unresolved are the config values whose ${VAR} or $(command) couldn't be
// expanded, by key path ("calendar.plugin[work].settings.token"), each with
// why ("calendar.plugin[work].settings.token: $(pass show work) exited 1").
// Those values stay unexpanded, in memory and on disk.
type Unresolved map[string]string

// Under is the first failure at path or below it, or nil.
func (u Unresolved) Under(path string) error {
	var keys []string
	for k := range u {
		if k == path || strings.HasPrefix(k, path+".") || strings.HasPrefix(k, path+"[") {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	return errors.New(u[keys[0]])
}

// Lines are the failures, one per line, in key order.
func (u Unresolved) Lines() []string {
	keys := make([]string, 0, len(u))
	for k := range u {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = u[k]
	}
	return out
}

// Expand expands c's ${VAR} and $(command) references as Load does,
// recording what each resolved to so Save writes the references back. For
// a config that didn't come from Load: the one the app's settings page
// sends back, which holds the references as written (see AsWritten).
func (c *Config) Expand() { expandConfig(c) }

// AsWritten is a copy of c with every expanded value back as written
// (${VAR}, $(command)): what may be shown or handed outside Tomoe (the
// app's frontend), so a fetched secret never leaves the process. c is
// unchanged; the copy isn't for use, as its references aren't expanded.
func (c *Config) AsWritten() *Config {
	data, err := json.Marshal(c)
	if err != nil {
		return DefaultConfig()
	}
	cp := &Config{}
	if err := json.Unmarshal(data, cp); err != nil {
		return DefaultConfig()
	}
	cp.resolved = c.resolved
	cp.unexpandForWrite() // swaps the values back; nothing to restore on a copy
	cp.resolved = nil
	return cp
}

// Unresolved are the values Load couldn't expand (see Unresolved).
func (c *Config) Unresolved() Unresolved { return c.unresolved }

// LogUnresolved says on w which values couldn't be expanded and are left
// empty, one line each; nothing when all could.
func (c *Config) LogUnresolved(w io.Writer) {
	for _, line := range c.unresolved.Lines() {
		_, _ = fmt.Fprintf(w, "config: couldn't expand %s (whatever uses it is off)\n", line)
	}
}

// shareUnresolved hands each entry whose consumer checks for them the
// failures under its own key path.
func (c *Config) shareUnresolved() {
	u := c.unresolved
	for i := range c.Publish {
		c.Publish[i].keyPath = entryPath("publish", publishNames(c.Publish), i)
		c.Publish[i].unresolved = u.Under(c.Publish[i].keyPath)
	}
	icals := make([]string, len(c.Calendar.ICal))
	for i, e := range c.Calendar.ICal {
		icals[i] = e.Name
	}
	for i := range c.Calendar.ICal {
		c.Calendar.ICal[i].unresolved = u.Under(entryPath("calendar.ical", icals, i))
	}
	plugins := make([]string, len(c.Calendar.Plugins))
	for i, e := range c.Calendar.Plugins {
		plugins[i] = e.Name
	}
	for i := range c.Calendar.Plugins {
		c.Calendar.Plugins[i].keyPath = entryPath("calendar.plugin", plugins, i)
		c.Calendar.Plugins[i].unresolved = u.Under(c.Calendar.Plugins[i].keyPath)
	}
	c.Calendar.Jev.unresolved = u.Under("calendar.jev.api_key")
	c.Calendar.ParticipantResolver.unresolved = u.Under("calendar.participant_resolver")
}

func publishNames(entries []PublishConfig) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return out
}

// entryPath is the key path of entry i of a list of named entries: by its
// name ("calendar.plugin[work]") when that names it alone, else by its
// index ("calendar.plugin[2]").
func entryPath(list string, names []string, i int) string {
	name := names[i]
	if name == "" || strings.ContainsAny(name, ".[]") {
		return fmt.Sprintf("%s[%d]", list, i)
	}
	for j, other := range names {
		if j != i && other == name {
			return fmt.Sprintf("%s[%d]", list, i)
		}
	}
	return list + "[" + name + "]"
}

// resolvedValue pairs a reference with what it resolved to.
type resolvedValue struct {
	expression string // what the file said, e.g. $(pass show ...)
	resolved   string // what it produced, e.g. the key itself
}

// unexpandForWrite swaps resolved values back to the expressions that
// produced them, and returns a function restoring what it changed.
//
// A value the caller has since edited is left alone: the edit is what they
// asked to save, and it is no longer the secret that was fetched. Only a
// value still identical to what expansion produced is turned back into its
// reference.
func (c *Config) unexpandForWrite() func() {
	if len(c.resolved) == 0 {
		return func() {}
	}
	changed := make(map[string]string, len(c.resolved))
	_ = walkStrings(reflect.ValueOf(c), "", func(path, value string) (string, error) {
		rv, ok := c.resolved[path]
		if !ok || value != rv.resolved {
			return value, nil
		}
		changed[path] = value
		return rv.expression, nil
	})
	return func() {
		_ = walkStrings(reflect.ValueOf(c), "", func(path, value string) (string, error) {
			if restored, ok := changed[path]; ok {
				return restored, nil
			}
			return value, nil
		})
	}
}

// stringVisitor transforms one configuration value in the walk. Returning the
// value unchanged leaves it alone.
type stringVisitor func(path, value string) (string, error)

// walkStrings rewrites, in place, every string reachable from a value,
// strings inside maps (settings = { ... } tables, nested ones and their
// arrays included) too. path names each the way a reader of config.toml
// would: "calendar.plugin[work].settings.token".
func walkStrings(v reflect.Value, path string, visit stringVisitor) error {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return walkStrings(v.Elem(), path, visit)

	case reflect.Struct:
		t := v.Type()
		for i := range v.NumField() {
			if !t.Field(i).IsExported() {
				continue
			}
			if err := walkStrings(v.Field(i), join(path, fieldName(t.Field(i))), visit); err != nil {
				return err
			}
		}

	case reflect.Slice, reflect.Array:
		names := elementNames(v)
		for i := range v.Len() {
			if err := walkStrings(v.Index(i), entryPath(path, names, i), visit); err != nil {
				return err
			}
		}

	case reflect.Map:
		for _, key := range v.MapKeys() {
			entry := v.MapIndex(key)
			kpath := join(path, fmt.Sprint(key.Interface()))
			switch entry.Kind() {
			case reflect.String:
				next, err := visit(kpath, entry.String())
				if err != nil {
					return err
				}
				v.SetMapIndex(key, reflect.ValueOf(next).Convert(entry.Type()))
			case reflect.Interface:
				// A plug-in's settings = { ... } (map[string]any): left as
				// written, and expanded when handed to the plug-in (see
				// ExpandSettings).
				continue
			default:
				// A map of structs cannot be addressed in place, so it is
				// copied, expanded and written back.
				copied := reflect.New(entry.Type()).Elem()
				copied.Set(entry)
				if err := walkStrings(copied, kpath, visit); err != nil {
					return err
				}
				v.SetMapIndex(key, copied)
			}
		}

	case reflect.String:
		if !v.CanSet() {
			return nil
		}
		next, err := visit(path, v.String())
		if err != nil {
			return err
		}
		v.SetString(next)
	}
	return nil
}

// ExpandSettings is a copy of a plug-in's settings = { ... } with ${VAR}
// and $(command) expanded in every string, nested tables and arrays
// included; strings without a $ and other values are copied as they are.
// path is the table's key path ("calendar.plugin[work].settings"). The
// first reference that can't be expanded, in key order, is the error,
// naming its key; settings are left as they were.
func ExpandSettings(settings map[string]any, path string) (map[string]any, error) {
	if settings == nil {
		return nil, nil
	}
	out, err := expandAny(settings, path)
	if err != nil {
		return nil, err
	}
	return out.(map[string]any), nil
}

// ExpandError is a reference that couldn't be expanded: Path is its key,
// and the message names it too.
type ExpandError struct {
	Path, Msg string
}

func (e *ExpandError) Error() string { return e.Msg }

func expandAny(x any, path string) (any, error) {
	switch x := x.(type) {
	case string:
		out, err := expandValue(x, path)
		if err != nil {
			return nil, &ExpandError{Path: path, Msg: err.Error()}
		}
		return out, nil
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make(map[string]any, len(x))
		for _, k := range keys {
			v, err := expandAny(x[k], join(path, k))
			if err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			v, err := expandAny(item, fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	default:
		return x, nil
	}
}

// CheckSettings tries expanding every plug-in's settings, as handing them
// over would, and records each failure like Load's (Unresolved, and the
// entry's Unresolved). It runs the settings' commands; `tomoe status` and
// `tomoe config` use it to list every failed key. The expanded values are
// thrown away.
func (c *Config) CheckSettings() {
	if c.unresolved == nil {
		c.unresolved = Unresolved{}
	}
	note := func(err error) error {
		var ee *ExpandError
		if errors.As(err, &ee) {
			c.unresolved[ee.Path] = ee.Msg
		}
		return err
	}
	for i := range c.Publish {
		if _, err := c.Publish[i].ExpandedSettings(); err != nil && c.Publish[i].unresolved == nil {
			c.Publish[i].unresolved = note(err)
		}
	}
	for i := range c.Calendar.Plugins {
		if _, err := c.Calendar.Plugins[i].ExpandedSettings(); err != nil && c.Calendar.Plugins[i].unresolved == nil {
			c.Calendar.Plugins[i].unresolved = note(err)
		}
	}
}

// elementNames are the Name fields of a list of entries ([[calendar.plugin]],
// [[publish]], ...), "" for an element without one.
func elementNames(v reflect.Value) []string {
	names := make([]string, v.Len())
	for i := range v.Len() {
		e := v.Index(i)
		for e.Kind() == reflect.Pointer || e.Kind() == reflect.Interface {
			if e.IsNil() {
				break
			}
			e = e.Elem()
		}
		if e.Kind() == reflect.Struct {
			if f := e.FieldByName("Name"); f.IsValid() && f.Kind() == reflect.String {
				names[i] = f.String()
			}
		}
	}
	return names
}

// join is a key path one level down.
func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// fieldName prefers the name the config file uses, so an error points at
// something the reader can find in their own file.
func fieldName(f reflect.StructField) string {
	if tag := f.Tag.Get("toml"); tag != "" {
		if name, _, _ := strings.Cut(tag, ","); name != "" {
			return name
		}
	}
	return f.Name
}
