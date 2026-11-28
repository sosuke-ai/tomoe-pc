package publish

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type nopPublisher struct{ c Config }

func (n *nopPublisher) Publish(context.Context, Transcript, *Receipt) (Receipt, error) {
	return Receipt{ID: n.c.Name}, nil
}

func init() {
	// Once per test binary: -count re-runs tests, not init.
	Register("test-nop", func(c Config) (Publisher, error) { return &nopPublisher{c: c}, nil })
	Register("test-twice", func(Config) (Publisher, error) { return &nopPublisher{}, nil })
}

func TestRegisterAndNew(t *testing.T) {
	p, err := New("test-nop", Config{Name: "wiki"})
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := p.Publish(context.Background(), Transcript{}, nil); r.ID != "wiki" {
		t.Errorf("the factory didn't get the config: receipt %+v", r)
	}
	if !strings.Contains(strings.Join(Kinds(), ","), "test-nop") {
		t.Errorf("Kinds() = %v, want test-nop listed", Kinds())
	}
	if _, err := New("no-such-kind", Config{}); err == nil || !strings.Contains(err.Error(), "test-nop") {
		t.Errorf("an unknown kind's error should list the kinds there are, got %v", err)
	}
}

func TestRegisterPanics(t *testing.T) {
	for name, kind := range map[string]string{"empty": "", "twice": "test-twice"} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("Register(%q) didn't panic", kind)
				}
			}()
			Register(kind, func(Config) (Publisher, error) { return &nopPublisher{}, nil })
		})
	}
}

// TestWireNames pins schema v1's JSON names: plug-ins in other languages
// read and write exactly these.
func TestWireNames(t *testing.T) {
	start := time.Date(2026, 11, 13, 9, 30, 0, 0, time.UTC)
	req := Request{
		Version:   Version,
		Action:    ActionPublish,
		Publisher: "mark",
		Settings:  map[string]any{"you_name": "Robin Vale"},
		Previous:  &Receipt{ID: "t-1", Revision: "r-1", Publisher: "mark", SessionID: "s-1", PublishedAt: start},
		Transcript: &Transcript{
			SessionID: "s-1", Title: "Planning sync", StartedAt: start, EndedAt: start.Add(time.Minute),
			DurationSeconds: 60, Platform: "Teams", Language: "en",
			CalendarTitle: "Planning sync", TeamsTitle: "Planning", Attendees: []Person{{Name: "Kai Moreno"}},
			Segments: []Segment{{StartMS: 1000, EndMS: 2500, Speaker: "You", You: true, Text: "Hello.", Language: "bn"}},
			Formats:  Formats{VTT: "WEBVTT\n"},
		},
	}
	got, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"action":"publish","publisher":"mark","settings":{"you_name":"Robin Vale"},` +
		`"previous":{"id":"t-1","revision":"r-1","publisher":"mark","session_id":"s-1","published_at":"2026-11-13T09:30:00Z"},` +
		`"transcript":{"session_id":"s-1","title":"Planning sync","started_at":"2026-11-13T09:30:00Z","ended_at":"2026-11-13T09:31:00Z",` +
		`"duration_seconds":60,"platform":"Teams","language":"en","calendar_title":"Planning sync","teams_title":"Planning",` +
		`"attendees":[{"name":"Kai Moreno"}],` +
		`"segments":[{"start_ms":1000,"end_ms":2500,"speaker":"You","you":true,"text":"Hello.","language":"bn"}],` +
		`"formats":{"vtt":"WEBVTT\n"}}}`
	if string(got) != want {
		t.Errorf("request JSON:\n got %s\nwant %s", got, want)
	}

	// Unset optional fields are left out, never null; segments is always a list.
	minimal, _ := json.Marshal(Transcript{SessionID: "s-2", Title: "x", StartedAt: start, Segments: []Segment{}})
	if want := `{"session_id":"s-2","title":"x","started_at":"2026-11-13T09:30:00Z","duration_seconds":0,"segments":[]}`; string(minimal) != want {
		t.Errorf("minimal transcript JSON:\n got %s\nwant %s", minimal, want)
	}

	var resp Response
	if err := json.Unmarshal([]byte(`{"version":1,"receipt":{"id":"t-2","url":"https://x/t-2","revision":"k","message":"m","extra":true}}`), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Receipt == nil || *resp.Receipt != (Receipt{ID: "t-2", URL: "https://x/t-2", Revision: "k", Message: "m"}) {
		t.Errorf("response parsed as %+v", resp.Receipt)
	}
}
