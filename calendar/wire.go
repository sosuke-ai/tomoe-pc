package calendar

import "time"

// Version is the calendar source plug-in protocol version this Tomoe
// speaks. See docs/calendar.md for the whole protocol.
const Version = 1

// ActionEvents asks a source for one local day's events.
const ActionEvents = "events"

// Request is what Tomoe asks a calendar source: written, as one JSON
// object, to the standard input of a "command" source's executable, one
// request per run, and handed to an in-process Source as it is.
//
//	{
//	  "version": 1,
//	  "action": "events",
//	  "source": "work",
//	  "settings": { "agent_id": "..." },
//	  "date": "2026-11-28",
//	  "time_zone": "America/Toronto",
//	  "from": "2026-11-28T00:00:00-05:00",
//	  "to": "2026-11-29T00:00:00-05:00"
//	}
//
// A source must ignore fields it doesn't know: later versions may add
// some.
type Request struct {
	Version int    `json:"version"`
	Action  string `json:"action"`
	// Source is the [[calendar.plugin]] entry's name.
	Source string `json:"source"`
	// Settings are the entry's settings = { ... }, with ${VAR} and
	// $(command) expanded.
	Settings map[string]any `json:"settings,omitempty"`
	// Date is the local calendar day asked for, YYYY-MM-DD.
	Date string `json:"date"`
	// TimeZone is the machine's IANA time zone, or "" when unknown.
	TimeZone string `json:"time_zone"`
	// From and To bound Date in the machine's zone; To is exclusive.
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Response is what a "command" source's executable prints, as one JSON
// object, on its standard output before exiting: the day's events, or an
// Error. An executable that fails exits non-zero, with Error set when it
// can say why; whatever it writes to standard error goes to Tomoe's log.
//
//	{"version": 1, "events": [ { "title": "...", "start_time": "...", ... } ]}
//	{"version": 1, "error": "not signed in: run tomoe-calendar-work login"}
//
// An empty events array is a valid answer ("nothing that day") and is
// cached like any other.
type Response struct {
	Version int     `json:"version"`
	Events  []Event `json:"events"`
	Error   string  `json:"error,omitempty"`
}
