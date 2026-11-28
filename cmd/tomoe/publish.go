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

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	ipublish "github.com/sosuke-ai/tomoe-pc/internal/publish"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

func init() {
	sessionPublishCmd.Flags().StringSlice("to", nil, "Publishers to send to, by name (default: the only one configured)")
	sessionPublishCmd.Flags().String("since", "", "Also send every session started on or after this date (YYYY-MM-DD)")
	sessionPublishCmd.Flags().Bool("dry-run", false, "Print exactly what each publisher would be given, and send nothing")
	sessionUnpublishCmd.Flags().StringSlice("from", nil, "Publishers to delete from, by name (default: every one it was sent to)")
	sessionCmd.AddCommand(sessionPublishCmd)
	sessionCmd.AddCommand(sessionUnpublishCmd)
}

var sessionPublishCmd = &cobra.Command{
	Use:   "publish [session-id...]",
	Short: "Send sessions' transcripts to the services set up in config.toml",
	Long: `Send sessions' transcripts to the services set up as [[publish]] entries in
config.toml (see docs/transcript-plugins.md). Nothing is sent anywhere unless
you set one up. Sending a session again updates or replaces the copy sent
before, rather than adding a second one.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true // the arguments were fine; a push failed
		to, _ := cmd.Flags().GetStringSlice("to")
		since, _ := cmd.Flags().GetString("since")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return publishSessions(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), args, since, to, dryRun)
	},
}

var sessionUnpublishCmd = &cobra.Command{
	Use:   "unpublish <session-id...>",
	Short: "Delete sessions' transcripts from the services they were sent to",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		from, _ := cmd.Flags().GetStringSlice("from")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return unpublishSessions(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), args, from)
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
	}, nil
}

// publishSessions sends the sessions named by ids (and, with since, every
// session started since then) to the publishers named by to.
func publishSessions(ctx context.Context, out, log io.Writer, ids []string, since string, to []string, dryRun bool) error {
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
	ids, err = sessionsToPublish(ids, since)
	if err != nil {
		return err
	}

	if dryRun {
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

	failed, sent := 0, 0
	for _, id := range ids {
		results, err := r.Publish(ctx, id, targets)
		if err != nil {
			return err
		}
		for _, res := range results {
			_, _ = fmt.Fprintf(out, "%s: %s\n", res.Target, ipublish.Describe(res))
			switch {
			case res.Err == nil:
				sent++
			case !errors.Is(res.Err, ipublish.ErrNothingSaid):
				failed++
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d failed", failed, failed+sent)
	}
	return nil
}

// sessionsToPublish is ids, each resolved to its full session id, then
// every session started on or after since, oldest first, each once.
func sessionsToPublish(ids []string, since string) ([]string, error) {
	if len(ids) == 0 && since == "" {
		return nil, errors.New("name the sessions to send (see `tomoe session list`), or give --since")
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

// unpublishSessions deletes the sessions named by ids from the publishers
// named by from (default: every one they were sent to).
func unpublishSessions(ctx context.Context, out, log io.Writer, ids, from []string) error {
	r, err := publishRunner(log)
	if err != nil {
		return err
	}
	targets, err := r.Pick(from)
	if err != nil {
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
