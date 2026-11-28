package publish

// Example: plugging in your own publisher.
//
// An external project that embeds Tomoe registers its publisher under a
// kind before Tomoe starts, without depending on Tomoe internals:
//
//	func init() {
//	    publish.Register("wiki", func(c publish.Config) (publish.Publisher, error) {
//	        space, _ := c.Settings["space"].(string)
//	        return &wikiPublisher{space: space}, nil
//	    })
//	}
//
// and the user adds it to config.toml:
//
//	[[publish]]
//	name = "team-wiki"
//	kind = "wiki"
//	settings = { space = "MEET" }
//
// A minimal publisher that writes each meeting to a wiki page and replaces
// that page when the meeting is sent again:
//
//	type wikiPublisher struct{ space string }
//
//	func (w *wikiPublisher) Publish(ctx context.Context, t publish.Transcript, prev *publish.Receipt) (publish.Receipt, error) {
//	    if prev != nil {
//	        if err := wikiUpdate(ctx, prev.ID, t); err == nil {
//	            return publish.Receipt{ID: prev.ID, Message: "updated the page"}, nil
//	        }
//	    }
//	    id, err := wikiCreate(ctx, w.space, t)
//	    return publish.Receipt{ID: id}, err
//	}
//
// Any other language plugs in through the built-in "command" kind: Tomoe
// runs the executable named by command = [...] and exchanges one Request
// and one Response with it as JSON (docs/transcript-plugins.md).
