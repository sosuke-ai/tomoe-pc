package calendar

// Example: implementing a custom Enricher.
//
// An external project that embeds Tomoe can plug in its own calendar
// resolver without depending on Tomoe internals. Register it after
// constructing the backend App and before Startup:
//
//	app := backend.NewApp()
//	app.SetCalendar(&staticEnricher{...})
//	// ... wails.Run(...) or app.Startup(ctx) ...
//
// The staticEnricher below returns a fixed set of events whose start times
// contain the session's start:
//
//	type staticEnricher struct{ events []*calendar.Event }
//
//	func (s *staticEnricher) Enrich(ctx context.Context, in calendar.MatchInput) (*calendar.Event, error) {
//	    for _, e := range s.events {
//	        if !in.StartTime.Before(e.StartTime) && !in.StartTime.After(e.EndTime) {
//	            return e, nil
//	        }
//	    }
//	    return nil, nil
//	}
//
// Example: registering an in-process calendar source.
//
// A source answers one local day at a time; Tomoe decides when to ask
// (daily, and again when a recording matches nothing), caches each day
// and matches recordings against it with the ICS feeds' events:
//
//	func init() {
//	    calendar.Register("directory", func(c calendar.SourceConfig) (calendar.Source, error) {
//	        team, _ := c.Settings["team"].(string)
//	        return &directorySource{team: team}, nil
//	    })
//	}
//
//	type directorySource struct{ team string }
//
//	func (d *directorySource) Events(ctx context.Context, req calendar.Request) ([]calendar.Event, error) {
//	    return lookUpMeetings(ctx, d.team, req.From, req.To) // events starting in [From, To)
//	}
//
// and the user adds it to config.toml:
//
//	[[calendar.plugin]]
//	name = "team"
//	kind = "directory"
//	settings = { team = "platform" }
