package publish

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/plugin"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/publish"
)

// Target is one configured publisher ([[publish]] entry).
type Target struct {
	Name    string
	Auto    bool
	Timeout time.Duration
	// Settings are the entry's settings as written (${VAR} and $(command)
	// unexpanded), for showing; the Publisher has them expanded.
	Settings  map[string]any
	Publisher publish.Publisher
}

// Targets makes the publishers cfgs configure, in order. log is where
// they log. An entry that can't be made is an error naming it; one with a
// value whose ${VAR} or $(command) couldn't be expanded is logged and left
// out.
func Targets(cfgs []config.PublishConfig, log io.Writer) ([]Target, error) {
	if log == nil {
		log = io.Discard
	}
	var out []Target
	seen := map[string]bool{}
	for i, c := range cfgs {
		if !ValidName(c.Name) {
			return nil, fmt.Errorf("[[publish]] entry %d: name %q must be letters, digits, '-' or '_'", i+1, c.Name)
		}
		if seen[c.Name] {
			return nil, fmt.Errorf("[[publish]] %q is configured twice", c.Name)
		}
		seen[c.Name] = true
		// Only this publisher is off when a value can't be expanded; the
		// rest still work.
		if err := c.Unresolved(); err != nil {
			_, _ = fmt.Fprintf(log, "publish: [[publish]] %q left out: couldn't expand %v\n", c.Name, err)
			continue
		}
		settings, err := c.ExpandedSettings()
		if err != nil {
			_, _ = fmt.Fprintf(log, "publish: [[publish]] %q left out: couldn't expand %v\n", c.Name, err)
			continue
		}
		kind := c.Kind
		if kind == "" {
			kind = KindCommand
		}
		command := c.Command
		if kind == KindCommand && len(command) == 0 {
			path, err := plugin.Find("tomoe-" + c.Name) // a plug-in shipped with Tomoe, or installed
			if err != nil {
				return nil, fmt.Errorf("[[publish]] %q: %w", c.Name, err)
			}
			command = []string{path}
		}
		timeout := time.Duration(c.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		p, err := publish.New(kind, publish.Config{
			Name:     c.Name,
			Command:  command,
			Timeout:  timeout,
			Settings: settings,
			Log:      log,
		})
		if err != nil {
			return nil, fmt.Errorf("[[publish]] %q: %w", c.Name, err)
		}
		out = append(out, Target{Name: c.Name, Auto: c.Auto, Timeout: timeout, Settings: c.Settings, Publisher: p})
	}
	return out, nil
}

// Runner pushes saved sessions to targets.
type Runner struct {
	Targets []Target
	// SessionsDir is where sessions are stored (config.SessionDir()).
	SessionsDir string
	Receipts    *Receipts
	// YourName names the user's own lines ([output] your_name).
	YourName string
	// Matches is Tomoe's own calendar match cache
	// (icalendar.DefaultStore()); nil leaves it out.
	Matches *icalendar.Store
}

// Result is how one push of one session to one target went.
type Result struct {
	SessionID string
	Title     string
	Target    string
	Receipt   publish.Receipt
	// Replaced: an earlier push of this session to this target was handed
	// to the publisher to update or replace.
	Replaced bool
	// UpToDate: the session was sent before and hasn't changed since, so
	// nothing was sent; Receipt is that earlier push's.
	UpToDate bool
	Err      error
}

// ErrNothingSaid is a session with no transcribed lines: there is nothing
// to send.
var ErrNothingSaid = errors.New("nothing was said in this session")

// ErrAlreadySent is a session sent to the target before and changed since,
// pushed without asking to replace that copy: a session goes out once
// unless the user sends it again on purpose.
var ErrAlreadySent = errors.New("already sent")

// ReplaceWarning is what sending a session again does, for the user to
// read before they do.
const ReplaceWarning = "replacing drops the copy sent before, with any shares made on it, " +
	"and the service redoes its notes (Mark sends their action items again)"

// Pick is the targets named, in config order, or every target when none
// is named. A name not configured is an error.
func (r *Runner) Pick(names []string) ([]Target, error) {
	if len(names) == 0 {
		return r.Targets, nil
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	var out []Target
	for _, t := range r.Targets {
		if want[t.Name] {
			out = append(out, t)
			delete(want, t.Name)
		}
	}
	if len(want) > 0 {
		missing := make([]string, 0, len(want))
		for n := range want {
			missing = append(missing, n)
		}
		sort.Strings(missing)
		return nil, fmt.Errorf("no publisher %q in config.toml (configured: %s)", strings.Join(missing, ", "), r.names())
	}
	return out, nil
}

func (r *Runner) names() string {
	if len(r.Targets) == 0 {
		return "none"
	}
	names := make([]string, len(r.Targets))
	for i, t := range r.Targets {
		names[i] = t.Name
	}
	return strings.Join(names, ", ")
}

// load reads the session with this id (a unique prefix will do) and
// builds the transcript publishers get.
func (r *Runner) load(id string) (publish.Transcript, error) {
	store := session.NewStore(r.SessionsDir)
	sess, err := store.Load(id)
	if err != nil {
		return publish.Transcript{}, err
	}
	return FromSession(store, r.Matches, filepath.Join(r.SessionsDir, sess.ID), sess, r.YourName), nil
}

// Request is what publishing session id to t would hand a "command"
// publisher, for showing the user exactly what would be sent. Nothing is
// run.
func (r *Runner) Request(id string, t Target) (publish.Request, error) {
	tr, err := r.load(id)
	if err != nil {
		return publish.Request{}, err
	}
	prev, err := r.Receipts.Load(tr.SessionID, t.Name)
	if err != nil {
		return publish.Request{}, err
	}
	return publish.Request{
		Version:    publish.Version,
		Action:     publish.ActionPublish,
		Publisher:  t.Name,
		Settings:   t.Settings,
		Previous:   prev,
		Transcript: &tr,
	}, nil
}

// Publish pushes the session with this id to each of targets and keeps
// each receipt. A target it was sent to before gets it again only with
// replace (see ReplaceWarning). Without, its Result is UpToDate when the
// session hasn't changed since, else ErrAlreadySent; nothing is sent
// either way. Only reading the session can fail as a whole; each target's
// own failure is in its Result.
func (r *Runner) Publish(ctx context.Context, id string, targets []Target, replace bool) ([]Result, error) {
	tr, err := r.load(id)
	if err != nil {
		return nil, err
	}
	var results []Result
	for _, t := range targets {
		res := Result{SessionID: tr.SessionID, Title: tr.Title, Target: t.Name}
		if len(tr.Segments) == 0 {
			res.Err = ErrNothingSaid
			results = append(results, res)
			continue
		}
		results = append(results, r.publishOne(ctx, tr, t, replace, res))
	}
	return results, nil
}

func (r *Runner) publishOne(ctx context.Context, tr publish.Transcript, t Target, replace bool, res Result) Result {
	unlock, err := r.lock(tr.SessionID, t.Name)
	if err != nil {
		res.Err = err
		return res
	}
	defer unlock()
	prev, err := r.Receipts.Load(tr.SessionID, t.Name)
	if err != nil {
		res.Err = err
		return res
	}
	digest := Digest(tr)
	if prev != nil && !replace {
		res.Receipt = *prev
		if prev.Digest == digest {
			res.UpToDate = true
		} else {
			res.Err = fmt.Errorf("%w on %s (id %s), and it has changed since", ErrAlreadySent, sentAt(*prev), prev.ID)
		}
		return res
	}
	res.Replaced = prev != nil
	ctx, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()
	rec, err := t.Publisher.Publish(ctx, tr, prev)
	if err != nil {
		res.Err = err
		return res
	}
	if strings.TrimSpace(rec.ID) == "" {
		res.Err = errors.New("returned a receipt without an id")
		return res
	}
	rec.Publisher = t.Name
	rec.SessionID = tr.SessionID
	rec.PublishedAt = time.Now().UTC().Truncate(time.Second)
	rec.Digest = digest
	res.Receipt = rec
	if err := r.Receipts.Save(rec); err != nil {
		res.Err = fmt.Errorf("sent, but keeping the receipt failed (a later push may make a second copy): %w", err)
	}
	return res
}

// Digest identifies a transcript as sent: a SHA-256 of its JSON.
func Digest(tr publish.Transcript) string {
	data, err := json.Marshal(tr)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Transcript is the session with this id as publishers would get it.
func (r *Runner) Transcript(id string) (publish.Transcript, error) { return r.load(id) }

// sentAt is when a receipt's push happened, in local time.
func sentAt(rec publish.Receipt) string {
	return rec.PublishedAt.Local().Format("2006-01-02 15:04")
}

// Unpublish takes back the session's pushes to each of targets that has a
// receipt, and forgets those receipts. Targets it was never pushed to are
// left out of the results.
func (r *Runner) Unpublish(ctx context.Context, id string, targets []Target) ([]Result, error) {
	store := session.NewStore(r.SessionsDir)
	sess, err := store.Load(id)
	if err != nil {
		return nil, err
	}
	var results []Result
	for _, t := range targets {
		res, ok := r.unpublishOne(ctx, sess, t)
		if ok {
			results = append(results, res)
		}
	}
	return results, nil
}

func (r *Runner) unpublishOne(ctx context.Context, sess *session.Session, t Target) (Result, bool) {
	res := Result{SessionID: sess.ID, Title: sess.Title, Target: t.Name}
	unlock, err := r.lock(sess.ID, t.Name)
	if err != nil {
		res.Err = err
		return res, true
	}
	defer unlock()
	prev, err := r.Receipts.Load(sess.ID, t.Name)
	if err != nil {
		res.Err = err
		return res, true
	}
	if prev == nil {
		return res, false
	}
	res.Receipt = *prev
	un, ok := t.Publisher.(publish.Unpublisher)
	if !ok {
		res.Err = fmt.Errorf("can't delete what it sent; delete %s there yourself", prev.ID)
		return res, true
	}
	ctx, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()
	if err := un.Unpublish(ctx, *prev); err != nil {
		res.Err = err
		return res, true
	}
	res.Err = r.Receipts.Delete(sess.ID, t.Name)
	return res, true
}

// pushLocks serializes pushes of one session to one target within the
// process (the app's auto-push and its Send button, say).
var pushLocks sync.Map // "<session id>/<target>" -> *sync.Mutex

// lock serializes pushes of one session to one target, within the process
// and across Tomoe's processes (the app, the daemon, the CLI), so the
// second sees the first's receipt instead of making another copy.
func (r *Runner) lock(sessionID, target string) (unlock func(), err error) {
	m, _ := pushLocks.LoadOrStore(sessionID+"/"+target, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	unlockDir, err := r.Receipts.lockSession(sessionID)
	if err != nil {
		mu.Unlock()
		return nil, err
	}
	return func() {
		unlockDir()
		mu.Unlock()
	}, nil
}

// Auto pushes a just-saved session to every target configured with
// auto = true that hasn't had it yet, reading config.toml afresh, and logs
// how each went to log. A session goes out by itself once; sending it
// again (after a rename, say) is the user's call.
// It only reads the session, and every failure is logged, never returned:
// the meeting is already saved, and a push that fails can be redone with
// `tomoe session publish`. Callers run it in a goroutine of its own so a
// slow service never holds up saving the next meeting.
func Auto(ctx context.Context, sessionID string, log io.Writer) {
	cfg, err := config.Load(config.Path())
	if err != nil {
		return // no config, no publishers
	}
	var auto []config.PublishConfig
	for _, c := range cfg.Publish {
		if c.Auto {
			auto = append(auto, c)
		}
	}
	if len(auto) == 0 {
		return
	}
	targets, err := Targets(auto, log)
	if err != nil {
		_, _ = fmt.Fprintf(log, "publish: not sending session %s: %v\n", sessionID, err)
		return
	}
	r := &Runner{Targets: targets, SessionsDir: config.SessionDir(), Receipts: NewReceipts(DefaultReceiptDir()), YourName: cfg.Output.YourName, Matches: icalendar.DefaultStore()}
	results, err := r.Publish(ctx, sessionID, targets, false) // once: never again by itself
	if err != nil {
		_, _ = fmt.Fprintf(log, "publish: not sending session %s: %v\n", sessionID, err)
		return
	}
	for _, res := range results {
		_, _ = fmt.Fprintf(log, "publish %s: session %s: %s\n", res.Target, res.SessionID, Describe(res))
	}
}

// Describe is one line saying how a push went.
func Describe(res Result) string {
	if res.Err != nil {
		return "not sent: " + res.Err.Error()
	}
	if res.UpToDate {
		return fmt.Sprintf("up to date: %q was sent on %s (id %s) and hasn't changed since", res.Title, sentAt(res.Receipt), res.Receipt.ID)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "sent %q", res.Title)
	if res.Receipt.URL != "" {
		fmt.Fprintf(&b, " -> %s", res.Receipt.URL)
	} else {
		fmt.Fprintf(&b, " (id %s)", res.Receipt.ID)
	}
	if res.Receipt.Message != "" {
		fmt.Fprintf(&b, ": %s", res.Receipt.Message)
	}
	return b.String()
}
