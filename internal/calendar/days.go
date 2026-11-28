package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/sosuke-ai/tomoe-pc/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/plugin"
)

// Day is one calendar source plug-in's answer for one local day, as cached
// in <days dir>/<source>/<date>.json.
type Day struct {
	Source string `json:"source"`
	// Date is the local day, YYYY-MM-DD; From and To are its bounds as
	// asked for (To exclusive) and TimeZone the zone they were in.
	Date      string    `json:"date"`
	TimeZone  string    `json:"time_zone,omitempty"`
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	FetchedAt time.Time `json:"fetched_at"`
	// Events are every event the source gave, cancelled and all-day ones
	// included (they are never matched, but are shown).
	Events []calendar.Event `json:"events"`
}

// DayCache keeps each calendar source plug-in's days: a folder per source
// under dir ($XDG_STATE_HOME/tomoe/calendar/days), a file per day, all
// private to the user since events name their attendees. Like the match
// cache it is local bookkeeping, never in the sessions folder; deleting it
// is always safe (the days are asked for again).
type DayCache struct {
	dir string
}

// NewDayCache keeps days under dir, created when first needed.
func NewDayCache(dir string) *DayCache { return &DayCache{dir: dir} }

// DefaultDayCacheDir is $XDG_STATE_HOME/tomoe/calendar/days.
func DefaultDayCacheDir() string { return filepath.Join(DefaultStoreDir(), "days") }

// validSourceName is what a [[calendar.plugin]] name may be: it names the
// source's folder.
var validSourceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ValidSourceName reports whether name can name a [[calendar.plugin]] entry.
func ValidSourceName(name string) bool { return validSourceName.MatchString(name) }

// dateLayout is how a Day's date is written.
const dateLayout = "2006-01-02"

func (c *DayCache) sourceDir(source string) (string, error) {
	if !ValidSourceName(source) {
		return "", fmt.Errorf("calendar days: bad source name %q", source)
	}
	return filepath.Join(c.dir, source), nil
}

func (c *DayCache) path(source, date string) (string, error) {
	dir, err := c.sourceDir(source)
	if err != nil {
		return "", err
	}
	if _, err := time.Parse(dateLayout, date); err != nil {
		return "", fmt.Errorf("calendar days: bad date %q", date)
	}
	return filepath.Join(dir, date+".json"), nil
}

// Load is source's cached date, or nil when it isn't cached (or the file
// is unreadable, which is logged by the caller as an error).
func (c *DayCache) Load(source, date string) (*Day, error) {
	path, err := c.path(source, date)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("calendar days: %w", err)
	}
	var d Day
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("calendar days: %s: %w", path, err)
	}
	return &d, nil
}

// Save writes d atomically, the file 0600 in a 0700 folder.
func (c *DayCache) Save(d *Day) error {
	path, err := c.path(d.Source, d.Date)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("calendar days: %w", err)
	}
	return writePrivate(path, data)
}

// Lock takes source's lock, which every Tomoe process holds while asking
// the source for a day or noting a refetch: with the app and the daemon
// both running, one asks and the other then reads what it got.
func (c *DayCache) Lock(ctx context.Context, source string) (unlock func(), err error) {
	dir, err := c.sourceDir(source)
	if err != nil {
		return nil, err
	}
	if err := mkdirPrivate(dir); err != nil {
		return nil, err
	}
	return plugin.LockDir(ctx, dir)
}

// refetchState is <source>/refetch.json: when a miss last made Tomoe ask
// the source for a day again.
type refetchState struct {
	At time.Time `json:"at"`
}

// LastRefetch is when a miss last made Tomoe ask source again (zero if
// never). Caller holds source's lock.
func (c *DayCache) LastRefetch(source string) time.Time {
	dir, err := c.sourceDir(source)
	if err != nil {
		return time.Time{}
	}
	data, err := os.ReadFile(filepath.Join(dir, "refetch.json"))
	if err != nil {
		return time.Time{}
	}
	var st refetchState
	if json.Unmarshal(data, &st) != nil {
		return time.Time{}
	}
	return st.At
}

// NoteRefetch records a refetch of source at at. Caller holds the lock.
func (c *DayCache) NoteRefetch(source string, at time.Time) error {
	dir, err := c.sourceDir(source)
	if err != nil {
		return err
	}
	data, _ := json.Marshal(refetchState{At: at})
	return writePrivate(filepath.Join(dir, "refetch.json"), data)
}

// mkdirPrivate makes dir and its missing parents readable by the user
// only, and tightens dir itself if an older Tomoe made it 0755.
func mkdirPrivate(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("calendar: %w", err)
	}
	_ = os.Chmod(dir, 0o700)
	return nil
}

// writePrivate writes data to path atomically (temp file and rename),
// readable by the user only.
func writePrivate(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := mkdirPrivate(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("calendar: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("calendar: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("calendar: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("calendar: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("calendar: %w", err)
	}
	return nil
}
