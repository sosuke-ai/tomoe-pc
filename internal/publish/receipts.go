package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/sosuke-ai/tomoe-pc/internal/plugin"
	"github.com/sosuke-ai/tomoe-pc/publish"
)

// receiptsDirName is where receipts live under Tomoe's state directory.
// They are kept outside the session's folder on purpose: session.json and
// its folder are the durable record of a meeting (and what gets backed
// up); a receipt is local bookkeeping about copies elsewhere.
const receiptsDirName = "published"

// DefaultReceiptDir is $XDG_STATE_HOME/tomoe/published (or
// ~/.local/state/tomoe/published).
func DefaultReceiptDir() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.Getenv("HOME")
		}
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "tomoe", receiptsDirName)
}

// validName is what a [[publish]] entry may be called: it names the
// receipt's file, so nothing that could leave the folder.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ValidName reports whether name can name a [[publish]] entry.
func ValidName(name string) bool { return validName.MatchString(name) }

// validSessionID reports whether id is a single folder name.
func validSessionID(id string) bool {
	return id != "" && id != "." && id != ".." && id == filepath.Base(id) && !strings.ContainsAny(id, `/\`)
}

// Receipts keeps the receipt of each session's last push to each
// publisher: <dir>/<session-id>/<publisher>.json, readable by the user
// only.
type Receipts struct {
	dir string
}

// NewReceipts keeps receipts under dir, created when first needed.
func NewReceipts(dir string) *Receipts {
	return &Receipts{dir: dir}
}

func (r *Receipts) path(sessionID, name string) (string, error) {
	if !validSessionID(sessionID) {
		return "", fmt.Errorf("bad session id %q", sessionID)
	}
	if !ValidName(name) {
		return "", fmt.Errorf("bad publisher name %q", name)
	}
	return filepath.Join(r.dir, sessionID, name+".json"), nil
}

// Load is the receipt of sessionID's last push to name, or nil if there
// is none.
func (r *Receipts) Load(sessionID, name string) (*publish.Receipt, error) {
	path, err := r.path(sessionID, name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading receipt: %w", err)
	}
	var rec publish.Receipt
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("reading receipt %s: %w", path, err)
	}
	return &rec, nil
}

// Save keeps rec as the receipt of rec.SessionID's push to rec.Publisher,
// replacing any earlier one.
func (r *Receipts) Save(rec publish.Receipt) error {
	path, err := r.path(rec.SessionID, rec.Publisher)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating receipt folder: %w", err)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+rec.Publisher+"-*.tmp")
	if err != nil {
		return fmt.Errorf("writing receipt: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing receipt: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing receipt: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("writing receipt: %w", err)
	}
	return nil
}

// Delete forgets sessionID's receipt for name; none is not an error.
func (r *Receipts) Delete(sessionID, name string) error {
	path, err := r.path(sessionID, name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("deleting receipt: %w", err)
	}
	return nil // the session's folder stays: it is what pushes lock
}

// List is every receipt kept for sessionID, by publisher name.
func (r *Receipts) List(sessionID string) ([]publish.Receipt, error) {
	if !validSessionID(sessionID) {
		return nil, fmt.Errorf("bad session id %q", sessionID)
	}
	entries, err := os.ReadDir(filepath.Join(r.dir, sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading receipts: %w", err)
	}
	var out []publish.Receipt
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if e.IsDir() || !ok || !ValidName(name) {
			continue
		}
		rec, err := r.Load(sessionID, name)
		if err != nil || rec == nil {
			continue
		}
		out = append(out, *rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Publisher < out[j].Publisher })
	return out, nil
}

// lockSession takes the lock every Tomoe process takes before pushing
// sessionID or changing its receipts: an exclusive flock on the session's
// receipt folder (made if missing).
func (r *Receipts) lockSession(sessionID string) (unlock func(), err error) {
	if !validSessionID(sessionID) {
		return nil, fmt.Errorf("bad session id %q", sessionID)
	}
	dir := filepath.Join(r.dir, sessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating receipt folder: %w", err)
	}
	return plugin.LockDir(context.Background(), dir)
}
