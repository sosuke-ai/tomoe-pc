package backend

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
	ipublish "github.com/sosuke-ai/tomoe-pc/internal/publish"
)

// autoPublish sends a just-saved session to the publishers set up with
// auto = true (none by default), in the background: a slow or failing
// service never holds up the save queue, and the session stays as saved.
func (a *App) autoPublish(id string) {
	go ipublish.Auto(context.Background(), id, os.Stdout)
}

// PublisherView is a publisher set up in config.toml ([[publish]]), for
// the Export dialog's Send buttons.
type PublisherView struct {
	Name string `json:"name"`
	Auto bool   `json:"auto"`
	// SentAt is when the session was last sent there (RFC 3339), "" if
	// never; URL opens that copy when the service gave one.
	SentAt string `json:"sent_at,omitempty"`
	URL    string `json:"url,omitempty"`
	// ResendWarning is what sending the session there again does, when it
	// was sent there before.
	ResendWarning string `json:"resend_warning,omitempty"`
}

// ListPublishers is the publishers set up in config.toml, and whether the
// session with this id was sent to each. Empty when there are none.
func (a *App) ListPublishers(sessionID string) ([]PublisherView, error) {
	a.fixSignals()
	cfg, err := config.Load(config.Path())
	if err != nil {
		return nil, nil // no config, no publishers
	}
	receipts := ipublish.NewReceipts(ipublish.DefaultReceiptDir())
	out := []PublisherView{}
	for _, c := range cfg.Publish {
		if !ipublish.ValidName(c.Name) {
			continue
		}
		v := PublisherView{Name: c.Name, Auto: c.Auto}
		if rec, err := receipts.Load(sessionID, c.Name); err == nil && rec != nil {
			v.URL = rec.URL
			if !rec.PublishedAt.IsZero() {
				v.SentAt = rec.PublishedAt.Format(time.RFC3339)
			}
			v.ResendWarning = "Resend: " + ipublish.ReplaceWarning + "."
		}
		out = append(out, v)
	}
	return out, nil
}

// PublishSession sends the session with this id to the publisher named,
// replacing the copy sent there before (the dialog says what that does:
// ipublish.ReplaceWarning), and says how it went.
func (a *App) PublishSession(sessionID, name string) (string, error) {
	a.fixSignals()
	cfg, err := config.Load(config.Path())
	if err != nil {
		return "", err
	}
	var entries []config.PublishConfig
	for _, c := range cfg.Publish {
		if c.Name == name {
			entries = append(entries, c)
		}
	}
	if len(entries) == 0 {
		return "", fmt.Errorf("no publisher %q in config.toml", name)
	}
	targets, err := ipublish.Targets(entries, os.Stdout)
	if err != nil {
		return "", err
	}
	r := &ipublish.Runner{Targets: targets, SessionsDir: config.SessionDir(), Receipts: ipublish.NewReceipts(ipublish.DefaultReceiptDir()), YourName: cfg.Output.YourName}
	results, err := r.Publish(context.Background(), sessionID, targets, true) // the button is the user asking
	if err != nil {
		return "", err
	}
	res := results[0]
	fmt.Printf("publish %s: session %s: %s\n", res.Target, res.SessionID, ipublish.Describe(res))
	if res.Err != nil {
		return "", res.Err
	}
	return ipublish.Describe(res), nil
}
