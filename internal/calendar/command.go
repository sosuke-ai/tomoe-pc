package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/plugin"
)

// KindCommand is the built-in kind of calendar source: run an executable
// for each request.
const KindCommand = "command"

// DefaultPluginTimeout bounds one request when the entry doesn't say.
// Generous: a plug-in may be an agent that takes a while.
const DefaultPluginTimeout = 120 * time.Second

// Bounds on what an executable may print: a day's events, and standard
// error for the log.
const (
	maxAnswerBytes = 4 << 20
	maxStderrBytes = 64 << 10
)

func init() {
	calendar.Register(KindCommand, newCommandSource)
}

// commandSource runs an executable for each request: Tomoe writes one
// calendar.Request to its standard input and reads one calendar.Response
// from its standard output.
type commandSource struct {
	name    string
	argv    []string
	timeout time.Duration
	log     io.Writer
}

func newCommandSource(c calendar.SourceConfig) (calendar.Source, error) {
	command := strings.TrimSpace(c.Command)
	if command == "" {
		return nil, errors.New("command is empty: give the executable to run, e.g. command = \"/path/to/tomoe-calendar-work\"")
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultPluginTimeout
	}
	log := c.Log
	if log == nil {
		log = io.Discard
	}
	return &commandSource{name: c.Name, argv: []string{plugin.ExpandHome(command)}, timeout: timeout, log: log}, nil
}

// answer is a Response as read off the wire: each event is decoded on its
// own, so one malformed event costs that event, not the day.
type answer struct {
	Events *[]json.RawMessage `json:"events"`
}

// Events runs the executable with action "events".
func (c *commandSource) Events(ctx context.Context, req calendar.Request) ([]calendar.Event, error) {
	var a answer
	err := plugin.Exec{
		Argv:      c.argv,
		Timeout:   c.timeout,
		MaxAnswer: maxAnswerBytes,
		MaxStderr: maxStderrBytes,
		Version:   calendar.Version,
		Log:       c.log,
		LogPrefix: "calendar " + c.name + ": ",
	}.Run(ctx, req, &a)
	if err != nil {
		return nil, err
	}
	if a.Events == nil {
		return nil, errors.New(`answered without "events" (an empty array means no events that day)`)
	}
	events := make([]calendar.Event, 0, len(*a.Events))
	bad := 0
	for _, raw := range *a.Events {
		var ev calendar.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			bad++
			continue
		}
		events = append(events, ev)
	}
	if bad > 0 {
		_, _ = fmt.Fprintf(c.log, "calendar %s: left out %d event(s) that don't fit the protocol (times must be RFC 3339 with an offset or Z)\n", c.name, bad)
	}
	return events, nil
}
