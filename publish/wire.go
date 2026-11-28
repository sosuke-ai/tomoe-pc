package publish

// Request is what Tomoe writes, as one JSON object, to the standard input
// of a "command" publisher's executable: one request per run. See
// docs/transcript-plugins.md for the whole protocol.
//
//	{
//	  "version": 1,
//	  "action": "publish",
//	  "publisher": "mark",
//	  "settings": { "you_name": "Imran Yousuf" },
//	  "previous": { "id": "...", "revision": "...", ... },
//	  "transcript": { "session_id": "...", "title": "...", "segments": [ ... ], ... }
//	}
type Request struct {
	Version int    `json:"version"`
	Action  string `json:"action"`
	// Publisher is the [[publish]] entry's name.
	Publisher string `json:"publisher"`
	// Settings are the entry's settings = { ... }, as written.
	Settings map[string]any `json:"settings,omitempty"`
	// Previous is the receipt of the last push of this session to this
	// publisher: nil for a first publish, always set for unpublish.
	Previous *Receipt `json:"previous,omitempty"`
	// Transcript is set for publish.
	Transcript *Transcript `json:"transcript,omitempty"`
}

// The actions a Request asks for.
const (
	// ActionPublish sends Transcript; the response carries its Receipt.
	ActionPublish = "publish"
	// ActionUnpublish deletes what Previous names; the response carries
	// no receipt.
	ActionUnpublish = "unpublish"
)

// Response is what the executable prints, as one JSON object, on its
// standard output before exiting: a Receipt for publish, or an Error. An
// executable that fails exits non-zero, with Error set when it can say
// why; whatever it writes to standard error goes to Tomoe's log.
//
//	{"version": 1, "receipt": {"id": "...", "url": "...", "revision": "...", "message": "..."}}
//	{"version": 1, "error": "not signed in: run tomoe-mark login"}
type Response struct {
	Version int      `json:"version"`
	Receipt *Receipt `json:"receipt,omitempty"`
	Error   string   `json:"error,omitempty"`
}
