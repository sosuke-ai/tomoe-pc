package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	ipublish "github.com/sosuke-ai/tomoe-pc/internal/publish"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

func init() {
	f := sessionPublishCmd.Flags()
	f.StringSlice("to", nil, "Publishers to send to, by name (default: the only one configured)")
	f.String("since", "", "Also every session started on or after this date (YYYY-MM-DD)")
	f.Bool("dry-run", false, "Print exactly what each publisher would be given, and send nothing")
	f.Bool("replace", false, "Send sessions sent before again, replacing those copies ("+ipublish.ReplaceWarning+")")
	f.Bool("remove", false, "Delete the sessions from where they were sent instead")
	f.StringSlice("from", nil, "With --remove: the publishers to delete from (default: every one they were sent to)")
	sessionCmd.AddCommand(sessionPublishCmd)
}

var sessionPublishCmd = &cobra.Command{
	Use:   "publish [session-id...]",
	Short: "Send sessions' transcripts to the services set up in config.toml",
	Long: `Send sessions' transcripts to the services set up as [[publish]] entries in
config.toml (see docs/transcript-plugins.md). Nothing is sent anywhere unless
you set one up. A session goes to each service once; --replace sends it again,
replacing the earlier copy. --remove deletes it from where it was sent.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		f := cmd.Flags()
		to, _ := f.GetStringSlice("to")
		from, _ := f.GetStringSlice("from")
		since, _ := f.GetString("since")
		dryRun, _ := f.GetBool("dry-run")
		replace, _ := f.GetBool("replace")
		remove, _ := f.GetBool("remove")
		switch {
		case remove && (dryRun || replace):
			return errors.New("--remove doesn't go with --dry-run or --replace")
		case !remove && len(from) > 0:
			return errors.New("--from goes with --remove; to send, name publishers with --to")
		}
		cmd.SilenceUsage = true // the arguments were fine; a push failed
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if remove {
			return unpublishSessions(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), args, since, append(to, from...))
		}
		return publishSessions(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), args, since, to, dryRun, replace)
	},
}

// publishRunner is the configured publishers, logging to log.
func publishRunner(log io.Writer) (*ipublish.Runner, error) {
	cfg := config.DefaultConfig()
	if config.Exists() {
		loaded, err := config.Load(config.Path())
		if err != nil {
			return nil, err
		}
		cfg = loaded
	}
	if len(cfg.Publish) == 0 {
		return nil, fmt.Errorf("no publishers are set up: add a [[publish]] entry to %s (see docs/transcript-plugins.md)", config.Path())
	}
	targets, err := ipublish.Targets(cfg.Publish, log)
	if err != nil {
		return nil, err
	}
	return &ipublish.Runner{
		Targets:     targets,
		SessionsDir: config.SessionDir(),
		Receipts:    ipublish.NewReceipts(ipublish.DefaultReceiptDir()),
		YourName:    cfg.Output.YourName,
		Matches:     icalendar.DefaultStore(),
	}, nil
}

// publishSessions sends the sessions named by ids (and, with since, every
// session started since then) to the publishers named by to. A session
// already sent to a publisher goes again only with replace: one named in
// ids is then an error, one --since found is just skipped.
func publishSessions(ctx context.Context, out, log io.Writer, ids []string, since string, to []string, dryRun, replace bool) error {
	r, err := publishRunner(log)
	if err != nil {
		return err
	}
	if len(to) == 0 && len(r.Targets) > 1 {
		names := make([]string, len(r.Targets))
		for i, t := range r.Targets {
			names[i] = t.Name
		}
		return fmt.Errorf("several publishers are set up (%s): pick with --to", strings.Join(names, ", "))
	}
	targets, err := r.Pick(to)
	if err != nil {
		return err
	}
	named, err := sessionsToPublish(ids, "")
	if err != nil && since == "" {
		return err
	}
	ids, err = sessionsToPublish(ids, since)
	if err != nil {
		return err
	}

	if dryRun {
		for _, t := range targets {
			if len(t.Settings) > 0 {
				_, _ = fmt.Fprintln(log, "Settings are shown as written: the plug-in gets them with ${VAR} and $(command) expanded.")
				break
			}
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false) // for reading: "-->", not "--\u003e"
		for _, id := range ids {
			for _, t := range targets {
				req, err := r.Request(id, t)
				if err != nil {
					return err
				}
				if err := enc.Encode(req); err != nil {
					return err
				}
			}
		}
		return nil
	}

	explicit := map[string]bool{}
	for _, id := range named {
		explicit[id] = true
	}
	failed, sent, already, alreadyNamed := 0, 0, 0, 0
	for _, id := range ids {
		results, err := r.Publish(ctx, id, targets, replace)
		if err != nil {
			return err
		}
		for _, res := range results {
			_, _ = fmt.Fprintf(out, "%s: %s\n", res.Target, ipublish.Describe(res))
			switch {
			case res.Err == nil:
				sent++
			case errors.Is(res.Err, ipublish.ErrAlreadySent):
				already++
				if explicit[res.SessionID] {
					alreadyNamed++
				}
			case !errors.Is(res.Err, ipublish.ErrNothingSaid):
				failed++
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if already > 0 {
		_, _ = fmt.Fprintf(out, "Add --replace to send again; %s.\n", ipublish.ReplaceWarning)
	}
	switch {
	case failed > 0:
		return fmt.Errorf("%d of %d failed", failed, failed+sent+already)
	case alreadyNamed > 0:
		return fmt.Errorf("%d already sent; nothing was replaced", alreadyNamed)
	}
	return nil
}

// sessionsToPublish is ids, each resolved to its full session id, then
// every session started on or after since, oldest first, each once.
func sessionsToPublish(ids []string, since string) ([]string, error) {
	if len(ids) == 0 && since == "" {
		return nil, errors.New("name the sessions (see `tomoe session list`), or give --since")
	}
	store := session.NewStore(config.SessionDir())
	var out []string
	seen := map[string]bool{}
	for _, id := range ids {
		sess, err := store.Load(id)
		if err != nil {
			return nil, err
		}
		if !seen[sess.ID] {
			seen[sess.ID] = true
			out = append(out, sess.ID)
		}
	}
	if since == "" {
		return out, nil
	}
	from, err := parseSince(since)
	if err != nil {
		return nil, err
	}
	all, err := store.List()
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt.Before(all[j].CreatedAt) })
	for _, sess := range all {
		if !sess.CreatedAt.Before(from) && !seen[sess.ID] {
			seen[sess.ID] = true
			out = append(out, sess.ID)
		}
	}
	return out, nil
}

// parseSince reads --since: a local date (YYYY-MM-DD) or an RFC 3339 time.
func parseSince(s string) (time.Time, error) {
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("--since %q: give a date as YYYY-MM-DD", s)
}

// unpublishSessions deletes the sessions named by ids (and, with since,
// every session started since then) from the publishers named by from
// (default: every one they were sent to).
func unpublishSessions(ctx context.Context, out, log io.Writer, ids []string, since string, from []string) error {
	r, err := publishRunner(log)
	if err != nil {
		return err
	}
	targets, err := r.Pick(from)
	if err != nil {
		return err
	}
	if ids, err = sessionsToPublish(ids, since); err != nil {
		return err
	}
	failed, done := 0, 0
	for _, id := range ids {
		results, err := r.Unpublish(ctx, id, targets)
		if err != nil {
			return err
		}
		if len(results) == 0 {
			_, _ = fmt.Fprintf(out, "%s: not sent anywhere\n", id)
		}
		for _, res := range results {
			if res.Err != nil {
				failed++
				_, _ = fmt.Fprintf(out, "%s: %q not deleted: %v\n", res.Target, res.Title, res.Err)
				continue
			}
			done++
			_, _ = fmt.Fprintf(out, "%s: deleted %q (id %s)\n", res.Target, res.Title, res.Receipt.ID)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d failed", failed, failed+done)
	}
	return nil
}
