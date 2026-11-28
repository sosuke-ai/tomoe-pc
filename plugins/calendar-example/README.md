# tomoe-calendar-example

A tiny calendar source plug-in for Tomoe, to try the protocol out and to
test against. It answers each request with the events in a JSON file that
start on the day asked for. Python 3.8 or later, standard library only.

It is an example, not something to install: Tomoe doesn't ship it, and CI
doesn't build it. The protocol is in [docs/calendar.md](../../docs/calendar.md).

```toml
[calendar]
enabled = true

[[calendar.plugin]]
name = "example"
command = "/path/to/tomoe-pc/plugins/calendar-example/tomoe-calendar-example"
settings = { file = "~/calendar-example.json" }
```

`~/calendar-example.json` is a list of events (or `{"events": [...]}`) in the
protocol's shape:

```json
[
  {
    "event_id": "example-1",
    "title": "Analytical engines review",
    "start_time": "2026-11-28T10:00:00-05:00",
    "end_time": "2026-11-28T10:30:00-05:00",
    "platform": "Teams",
    "my_response": "accepted",
    "organizer": { "name": "Ada Lovelace", "email": "ada@example.com" },
    "participants": [
      { "name": "Ada Lovelace", "email": "ada@example.com", "response_status": "accepted", "is_organizer": true },
      { "name": "Alan Turing", "email": "alan@example.com", "response_status": "tentative" }
    ]
  }
]
```

Then `tomoe calendar --date 2026-11-28` shows it. To see exactly what Tomoe
sends and gets, run it by hand:

```sh
echo '{"version":1,"action":"events","source":"example","settings":{"file":"~/calendar-example.json"},
       "date":"2026-11-28","time_zone":"America/Toronto",
       "from":"2026-11-28T00:00:00-05:00","to":"2026-11-29T00:00:00-05:00"}' |
  plugins/calendar-example/tomoe-calendar-example
```
