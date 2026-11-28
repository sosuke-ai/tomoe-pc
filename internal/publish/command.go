// Package publish implements Tomoe's side of sending meeting transcripts to
// other services: the built-in "command" publisher, which runs an
// executable and talks to it in JSON (so a publisher can be written in any
// language), the receipts kept of what was sent, and the pushes the CLI and
// the app make.
//
// The public seam is github.com/sosuke-ai/tomoe-pc/publish. Nothing in this
// package is exported to consumers outside the module.
package publish

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/plugin"
	"github.com/sosuke-ai/tomoe-pc/publish"
)

// KindCommand is the built-in kind: run an executable per push.
const KindCommand = "command"

// DefaultTimeout bounds one push when the entry doesn't say.
const DefaultTimeout = 120 * time.Second

// Bounds on what an executable may print. An answer is one small JSON
// object; standard error is for the log.
const (
	maxAnswerBytes = 1 << 20
	maxStderrBytes = 64 << 10
)

func init() {
	publish.Register(KindCommand, newCommand)
}

// command is a publisher that runs an executable for each push: Tomoe
// writes one publish.Request to its standard input and reads one
// publish.Response from its standard output.
type command struct {
	name     string
	argv     []string
	timeout  time.Duration
	settings map[string]any
	log      io.Writer
}

func newCommand(c publish.Config) (publish.Publisher, error) {
	if len(c.Command) == 0 || strings.TrimSpace(c.Command[0]) == "" {
		return nil, errors.New("command is empty: give the executable to run, e.g. command = [\"/path/to/tomoe-mark\"]")
	}
	argv := append([]string(nil), c.Command...)
	argv[0] = plugin.ExpandHome(argv[0])
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	log := c.Log
	if log == nil {
		log = io.Discard
	}
	return &command{name: c.Name, argv: argv, timeout: timeout, settings: c.Settings, log: log}, nil
}

// Publish runs the executable with action "publish".
func (c *command) Publish(ctx context.Context, t publish.Transcript, prev *publish.Receipt) (publish.Receipt, error) {
	resp, err := c.run(ctx, publish.Request{
		Version:    publish.Version,
		Action:     publish.ActionPublish,
		Publisher:  c.name,
		Settings:   c.settings,
		Previous:   prev,
		Transcript: &t,
	})
	if err != nil {
		return publish.Receipt{}, err
	}
	if resp.Receipt == nil || strings.TrimSpace(resp.Receipt.ID) == "" {
		return publish.Receipt{}, errors.New("answered without a receipt id")
	}
	return *resp.Receipt, nil
}

// Unpublish runs the executable with action "unpublish".
func (c *command) Unpublish(ctx context.Context, r publish.Receipt) error {
	_, err := c.run(ctx, publish.Request{
		Version:   publish.Version,
		Action:    publish.ActionUnpublish,
		Publisher: c.name,
		Settings:  c.settings,
		Previous:  &r,
	})
	return err
}

// run runs the executable once with req on its standard input and returns
// its answer (see plugin.Exec.Run). Standard error goes to the log, line
// by line; nothing of the request (settings, transcript) is logged.
func (c *command) run(ctx context.Context, req publish.Request) (*publish.Response, error) {
	var resp publish.Response
	err := plugin.Exec{
		Argv:      c.argv,
		Timeout:   c.timeout,
		MaxAnswer: maxAnswerBytes,
		MaxStderr: maxStderrBytes,
		Version:   publish.Version,
		Log:       c.log,
		LogPrefix: "publish " + c.name + ": ",
	}.Run(ctx, req, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}
