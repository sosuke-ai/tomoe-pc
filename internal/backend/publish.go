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
	// Changed: sent there before, and the session has changed since, so
	// sending it again would replace that copy (ResendWarning says what
	// that does). Sent and unchanged, sending again just says so.
	Changed       bool   `json:"changed,omitempty"`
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
	digest := ""
	r := &ipublish.Runner{SessionsDir: config.SessionDir(), Receipts: receipts, YourName: cfg.Output.YourName, Matches: a.cal.Matches()}
	if tr, err := r.Transcript(sessionID); err == nil {
		digest = ipublish.Digest(tr)
	}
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
			if rec.Digest != digest {
				v.Changed = true
				v.ResendWarning = "Changed since it was sent: " + ipublish.ReplaceWarning + "."
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// PublishSession sends the session with this id to the publisher named,
// and says how it went. Sent there before, it goes again only with
// replace, which the dialog asks for after showing what replacing does
// (PublisherView.ResendWarning); unchanged, it just says it's up to date.
func (a *App) PublishSession(sessionID, name string, replace bool) (string, error) {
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
	r := &ipublish.Runner{Targets: targets, SessionsDir: config.SessionDir(), Receipts: ipublish.NewReceipts(ipublish.DefaultReceiptDir()), YourName: cfg.Output.YourName, Matches: a.cal.Matches()}
	results, err := r.Publish(context.Background(), sessionID, targets, replace)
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
