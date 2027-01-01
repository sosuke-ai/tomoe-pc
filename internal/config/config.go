package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// Config is the top-level configuration, mapped to ~/.config/tomoe/config.toml.
type Config struct {
	Hotkey        HotkeyConfig        `toml:"hotkey"`
	Audio         AudioConfig         `toml:"audio"`
	Transcription TranscriptionConfig `toml:"transcription"`
	Output        OutputConfig        `toml:"output"`
	Dictation     DictationConfig     `toml:"dictation"`
	Publish       []PublishConfig     `toml:"publish,omitempty"`
	Meeting       MeetingConfig       `toml:"meeting"`
	Multilingual  MultilingualConfig  `toml:"multilingual"`
	Calendar      CalendarConfig      `toml:"calendar"`

	// resolved records ${VAR} / $(cmd) expansions applied during Load, so
	// Save can write the original expressions back rather than the resolved
	// secrets. Populated by expandConfig. Not part of the TOML schema.
	resolved map[string]resolvedValue
	// unresolved are the expansions that failed (see Unresolved).
	unresolved Unresolved
}

// HotkeyConfig holds global hotkey settings.
type HotkeyConfig struct {
	Binding        string `toml:"binding"`
	MeetingBinding string `toml:"meeting_binding"`
}

// AudioConfig holds audio capture settings.
type AudioConfig struct {
	Device string `toml:"device"`
}

// TranscriptionConfig holds transcription engine settings.
type TranscriptionConfig struct {
	// GPUEnabled lets models run on an NVIDIA GPU. Whether there is one
	// that works is checked at every load (gpu.Usable), and the CPU is
	// used otherwise; false always uses the CPU.
	GPUEnabled bool `toml:"gpu_enabled"`
	// GPUUnloadMinutes is how long the transcription model may sit on the
	// GPU unused, with nothing recording, before it's released to give the
	// memory back; it loads again (a few seconds) when dictation or a
	// meeting starts. 0 keeps it loaded.
	GPUUnloadMinutes int     `toml:"gpu_unload_minutes"`
	ModelPath        string  `toml:"model_path"`
	HotwordsFile     string  `toml:"hotwords_file"`
	HotwordsScore    float32 `toml:"hotwords_score"`
	DecodingMethod   string  `toml:"decoding_method"` // "greedy_search" or "modified_beam_search"
	MaxActivePaths   int     `toml:"max_active_paths"`
	// TwoPass enables two-pass live transcription for English meetings
	// when the English streaming model is downloaded: streaming text as
	// it's spoken, refined by Parakeet once each utterance ends. false
	// keeps single-pass (Parakeet only, text appears per utterance).
	TwoPass bool `toml:"two_pass"`
	// Model is the transcription model: "auto" (the default) uses Cohere
	// Transcribe for English, the most accurate there of the models
	// compared, and the multilingual Parakeet v3 for other languages;
	// "parakeet-v2-en" or "parakeet-v3" pick those instead, and
	// "parakeet-v3" restores the previous behavior (models.ASRModels).
	Model string `toml:"model"`
	// LiveModel is the streaming model for the live text shown while
	// people speak (two_pass). "auto" is NeMo's streaming FastConformer:
	// on two meetings it differed from the final text on 25-38% of words
	// against 41-52% for the previous LibriSpeech Zipformer, for the same
	// CPU and ~275 MB more memory. "zipformer-2023" restores the previous
	// model; "nemotron-560" is closer still (18-31%) but needs ~1.9 GB and
	// three times the CPU (models.LiveModels).
	LiveModel string `toml:"live_model"`
}

// OutputConfig holds output behavior settings.
type OutputConfig struct {
	AutoPaste      bool    `toml:"auto_paste"`
	Clipboard      bool    `toml:"clipboard"`
	SilenceTimeout float64 `toml:"silence_timeout"` // auto-stop dictation after N seconds of silence (0=disabled)
	// YourName names your own lines (your microphone's "You") in WebVTT
	// exports and in transcripts sent to plug-ins; "" keeps "You".
	YourName string `toml:"your_name,omitempty"`
}

// DictationConfig holds settings for dictation done by other programs.
type DictationConfig struct {
	// API lets other programs of yours transcribe audio clips through the
	// daemon's loaded model: HTTP over the Unix socket
	// $XDG_RUNTIME_DIR/tomoe/stt.sock, which only your user can open (see
	// internal/sttapi and docs/dictation-api.md). On by default.
	API bool `toml:"api"`
	// StartAtLogin has the daemon start with your desktop session: on
	// Linux with systemd, the daemon installs and enables the user unit
	// tomoe.service each time it starts, and false removes it. On by
	// default, so that the API is there without a setup step.
	StartAtLogin bool `toml:"start_at_login"`
}

// MultilingualConfig holds multilingual transcription settings.
type MultilingualConfig struct {
	Enabled     bool     `toml:"enabled"`
	Languages   []string `toml:"languages"`    // e.g. ["en", "bn"]
	DefaultLang string   `toml:"default_lang"` // fallback language: "en"
}

// MeetingConfig holds Phase 2 meeting transcription settings.
//
// The speaker-clustering and video-hint-timing fields below (from
// SpeakerThreshold down) are hot-reloaded: internal/backend and
// internal/daemon both watch config.toml's mtime and re-apply these
// live via speaker.Tracker.SetTuning, so they can be retuned without a
// rebuild or even a relaunch — added after a real live-tuning session
// (see speaker.DefaultThreshold's doc comment) needed several
// rebuild+relaunch cycles just to test one constant change at a time.
type MeetingConfig struct {
	DefaultSources     string  `toml:"default_sources"`     // "mic", "monitor", "both"
	MonitorDevice      string  `toml:"monitor_device"`      // monitor source device name; "" = default monitor (Linux), "none" = mic only
	SpeakerThreshold   float64 `toml:"speaker_threshold"`   // cosine similarity threshold for a confident speaker match
	MaxSpeechDuration  float64 `toml:"max_speech_duration"` // seconds
	MinSilenceDuration float64 `toml:"min_silence_duration"`
	// MinSpeechLevelDB drops utterances quieter than this (RMS dBFS)
	// before transcription: room noise the speech detector mistakes for
	// speech, which the model fills with invented words. 0 keeps all.
	MinSpeechLevelDB float64 `toml:"min_speech_level_db"`
	// MicLevelMarginDB drops mic utterances more than this many dB below
	// the user's typical level on their own microphone (background
	// sounds, people further away). 0 turns it off.
	MicLevelMarginDB float64 `toml:"mic_level_margin_db"`
	// TurnMode transcribes a speaker's turn at once instead of each
	// pause-separated utterance: lines keep growing across pauses until
	// the other side speaks, the diarizer or meeting window signals a
	// speaker change, a pause passes TurnMaxGap seconds or the line would
	// pass TurnMaxSeconds. More context per decode (13% more judged
	// errors fixed on five reference meetings) for about 0.3 points of
	// speaker accuracy; false restores one line per utterance.
	TurnMode       bool    `toml:"turn_mode"`
	TurnMaxSeconds float64 `toml:"turn_max_seconds"`
	TurnMaxGap     float64 `toml:"turn_max_gap"` // seconds
	// DecodePad is seconds of silence put before and after each line's
	// audio when it's transcribed. Without it Cohere drops a last syllable
	// that stops abruptly (a 1:1 had 7 lines ending "shouldn", "What'";
	// a replay reproduced 6, and 0.25 s fixed those 6 while staying
	// neutral on five reference meetings). 0 restores the previous
	// behavior.
	DecodePad float64 `toml:"decode_pad"`
	// TurnInterjection is the longest utterance (seconds) from one side,
	// mic or meeting audio, that doesn't end the other side's turn: a
	// "mm" or "yeah" over someone talking stays its own line instead of
	// splitting theirs in two. On two meetings it cut such splits from
	// 31 to 18, with speakers unchanged on five. 0 restores the previous
	// behavior (any utterance ends the other side's turn).
	TurnInterjection float64 `toml:"turn_interjection"`
	// SplitAtHighlight cuts meeting audio where the meeting window's
	// highlight moves to someone else, even with no pause there, so a
	// speaker who cuts in gets their own line instead of sharing one
	// with whoever was talking. Needs video hints (macOS). false restores
	// the previous behavior (lines only end at pauses).
	SplitAtHighlight bool `toml:"split_at_highlight"`
	// HighlightShortLines gives a short meeting-audio line (1.5 s or less)
	// to the person the meeting window's highlight showed for all of it,
	// rather than whoever its little audio sounds most like. false
	// restores the previous behavior.
	HighlightShortLines bool `toml:"highlight_short_lines"`
	// LiveLabelsFromHighlight labels a live line the timeline hasn't
	// reached yet with the meeting window's name before the live pass's
	// voice match, and shows that name (or "New speaker") instead of the
	// live pass's own numbering before the first recluster. The live
	// voice match split one person into 5-25 clusters a meeting. Final
	// labels are unaffected. false restores the previous live labels.
	LiveLabelsFromHighlight bool `toml:"live_labels_from_highlight"`
	// DecodeAsync (single pass) decodes finished lines on their own worker,
	// so a slow decode never stops the meeting audio being read: on an
	// overloaded machine the transcript is late, not missing (decoding
	// inline once lost 14% of a meeting's audio). false decodes inline.
	DecodeAsync bool `toml:"decode_async"`
	// DiarizeRoomSplit uses the meeting window to keep a meeting room's
	// audio (the room device's tile) apart from everyone else's, and
	// clusters it on its own, more finely (RoomSplitThreshold; two room
	// clusters merge only at RoomSplitMerge similarity), so the room's
	// people come out as separate speakers instead of one. On a labelled
	// room meeting: speakers right 94.7 -> 98.1%. Meetings without a room
	// tile are unchanged. false: one clustering for everyone, as before.
	DiarizeRoomSplit   bool    `toml:"diarize_room_split"`
	RoomSplitThreshold float64 `toml:"room_split_threshold"`
	RoomSplitMerge     float64 `toml:"room_split_merge"`
	// VoiceRecognition picks the engine that recognizes people by voice
	// across meetings (see package voiceid): "" or "none" for none, the
	// default, so no voice prints are kept or used and speakers are named
	// only from the meeting itself (its window's tiles, the user's names,
	// its Teams transcript); "local" for the built-in voice profiles
	// (internal/voices); or the name of an engine an embedding project
	// registered. Use VoiceEngine, which honours VoiceProfiles.
	//
	// The local engine keeps a voice profile for each person, learnt from
	// meetings where their own tile was lit, the user named them or the
	// meeting's Teams transcript did (DataDir/voices/<speaker model>.json,
	// fingerprints only), and names speakers the meeting window can't (in
	// a room, on the phone, with no window) by who they sound like: at
	// least VoiceProfileThreshold alike, ahead of the next profile by
	// VoiceProfileMargin. On saved meetings: 112 of 119 voices named, all
	// right; 1 of 57 voices with no profile misnamed.
	VoiceRecognition string `toml:"voice_recognition"`
	// VoiceProfiles is the older switch for the local engine: true with
	// VoiceRecognition unset is VoiceRecognition = "local".
	VoiceProfiles         bool    `toml:"voice_profiles"`
	VoiceProfileThreshold float64 `toml:"voice_profile_threshold"`
	VoiceProfileMargin    float64 `toml:"voice_profile_margin"`
	// SnapReadsToInvitees corrects a name read from the meeting window on
	// a saved meeting to the spelling of the meeting's invitee it is a
	// misread of (the companion app's calendar.json in the session's
	// folder): the one invitee within an edit or two (a fifth of the
	// name's letters, at most two). A read close to no invitee, or to two,
	// is left as read; nothing is ever named outside the invitee list.
	// Applies wherever saved meetings' reads are used (rediarizing,
	// learning voice profiles, their clips); a meeting being recorded has
	// no calendar.json yet. On 25 saved meetings with a Teams transcript,
	// every one of the 27 read spellings it changed became a name in the
	// transcript, and none moved away from one. false: reads as the
	// window showed them.
	SnapReadsToInvitees bool `toml:"snap_reads_to_invitees"`
	// VoiceProfileMinMeetings: a profile names nobody until it's been
	// heard in this many meetings, unless the user confirmed it or named
	// the person themselves (1: any profile names voices, as before).
	VoiceProfileMinMeetings int `toml:"voice_profile_min_meetings"`
	// RefineSpeakerCuts, after each meeting is saved, moves each cut
	// between back-to-back speakers to where the voice changes, from short
	// fingerprints across it (a low-priority job, about 2 minutes of one
	// core per meeting hour; diarizing during the meeting must be on). On
	// 11 changes marked by ear in a meeting with two rooms: median error
	// 0.95 -> 0.23 s; but on a second meeting, whose cuts were mostly
	// right, it made them worse (0.00 -> 0.47 s), so it's experimental.
	// false: cuts stay where the diarization put them.
	RefineSpeakerCuts bool `toml:"refine_speaker_cuts"`
	AutoSave          bool `toml:"auto_save"`   // save session on stop
	AutoDetect        bool `toml:"auto_detect"` // auto-detect meetings: an app using mic and speaker at once (PulseAudio on Linux, CoreAudio on macOS)

	// StickyGraceWindow/StickyThresholdMargin/MinAssignDuration/
	// ShortSegmentGraceWindow mirror speaker.Tuning's fields exactly
	// (seconds here instead of time.Duration, since TOML has no
	// duration type) — see speaker.Tuning's doc comment for what each
	// one does.
	StickyGraceWindow       float64 `toml:"sticky_grace_window"`
	StickyThresholdMargin   float64 `toml:"sticky_threshold_margin"`
	MinAssignDuration       float64 `toml:"min_assign_duration"`
	ShortSegmentGraceWindow float64 `toml:"short_segment_grace_window"`

	// SplitOnSpeakerChange makes the post-meeting diarization pass split a
	// transcript line wherever the speaker changes mid-line (a quick
	// "Right." from someone else), instead of giving the whole line one
	// speaker. Off by default like main until proven on real recordings
	// (`tomoe eval` scores both).
	SplitOnSpeakerChange bool `toml:"split_on_speaker_change"`

	// MinSpeakerWords gives the lines of any diarized speaker who says
	// fewer words than this in the whole meeting to a neighbouring
	// speaker when diarizing during the meeting: such "speakers" are
	// diarization flickers, each shown as its own "Person N" line (see
	// session.AbsorbSmallSpeakers). 0 keeps every speaker, as before.
	MinSpeakerWords int `toml:"min_speaker_words"`
	// MinSpeakerSeconds does the same by voice, first: a diarized speaker
	// heard for less than this in the whole meeting joins the speaker
	// whose voice is most like theirs (diarize.Prepared.AbsorbSmallClusters).
	// Final labels only, when diarizing during the meeting. 0 turns it off.
	MinSpeakerSeconds float64 `toml:"min_speaker_seconds"`
	// LiveFoldSmallSpeakers shows the same folding while the meeting is
	// recorded (diarizing during the meeting): a speaker still under
	// MinSpeakerSeconds 10 s after they started is shown as the voice
	// they're most like, and a label still under MinSpeakerWords 20 s after
	// its first line takes a neighbouring line's label. Each recluster
	// decides afresh, so a voice that grows gets its own label back. On 19
	// recorded meetings (69 people), persons shown by the end of the
	// meeting fell from 265 to 85, with a new voice labelled about as quickly as
	// before. false shows every speaker the reclusters find, as before;
	// final labels are the same either way.
	LiveFoldSmallSpeakers bool `toml:"live_fold_small_speakers"`

	// SpeakerModel is the speaker embedding model used to tell voices
	// apart, live and after the meeting: a models.SpeakerModels ID, or
	// "auto" for the English-trained model in English meetings and the
	// base model otherwise.
	SpeakerModel string `toml:"speaker_model"`

	// DiarizeDuringMeeting runs Tomoe's own diarizer while the meeting is
	// recorded instead of sherpa-onnx's after it: labels improve as the
	// meeting goes on and the final ones are ready when it ends (see
	// docs/speaker-pipeline-design.md). On by default; false restores the
	// pass after the meeting exactly as before (sherpa-onnx in a
	// subprocess), and it falls back to that by itself if the in-process
	// diarizer can't load.
	// DiarizeStride fingerprints every nth analysis window (the CPU
	// budget) and DiarizeRecluster is the seconds of audio between
	// reclusters.
	DiarizeDuringMeeting bool    `toml:"diarize_during_meeting"`
	DiarizeStride        int     `toml:"diarize_stride"`
	DiarizeRecluster     float64 `toml:"diarize_recluster"`

	// VideoHintLearnInterval is the time between looks at the meeting
	// window while a speaker still needs naming or right after a speaker
	// change, and VideoHintCheckInterval the time between looks that only
	// confirm known names (seconds; see videohint.Watcher). Both default
	// to 1 s: on five tuned meetings, looking every 1 s named the saved
	// transcript within 0.1 points of every 0.35 s for about a third of the
	// CPU (docs/speaker-attribution-research.md). 0.35 restores the old
	// learning rate, which RecordForTuning still uses.
	// VideoHintWindow is which window video hints watch: "" finds the
	// Teams or Zoom meeting window, "none" turns them off, anything else is an
	// app's name (its largest window). An app without a rule is still
	// captured, for writing one from its saved frames.
	VideoHintWindow string `toml:"video_hint_window"`

	VideoHintLearnInterval float64 `toml:"video_hint_learn_interval"`
	VideoHintCheckInterval float64 `toml:"video_hint_check_interval"`

	// RecordForTuning records meetings at full detail for working out
	// the best settings offline (`tomoe eval --session`): video hints
	// look every tuningLookInterval (or the learning rate, if faster)
	// throughout, so sparser rates can be simulated, keep every distinct
	// full frame (about 250 MB an hour), and diarization fingerprints
	// every window. Off by default; costs more CPU and disk while on.
	RecordForTuning bool `toml:"record_for_tuning"`

	// LiveFeed serves the meeting transcript, as it is written, to other
	// programs on this computer over a Unix socket only the user can open
	// (~/.local/share/tomoe/live.sock; protocol in internal/livefeed), for
	// a local consumer that wants lines, revisions and speaker relabels
	// as they happen rather than the saved session afterwards. Off by
	// default, and nothing listens or is encoded while it is: transcription
	// is unchanged either way, since a client that falls behind is
	// disconnected rather than waited for. Applied from the settings page
	// at once; an edit to config.toml itself takes effect on the next
	// launch.
	LiveFeed bool `toml:"live_feed"`
}

// VideoHintsOn reports whether video hints run: on macOS (the only platform
// that captures the meeting window) unless switched off. Its text-reading
// models are only fetched then.
func (m MeetingConfig) VideoHintsOn() bool {
	return runtime.GOOS == "darwin" && m.VideoHintWindow != "none"
}

// tuningLookInterval is the look rate (seconds) RecordForTuning records
// at: replays can thin a dense recording to any sparser rate, not the
// reverse.
const tuningLookInterval = 0.35

// VideoHintTiming is VideoHintLearnInterval and VideoHintCheckInterval
// as durations, with defaults for unset values; while RecordForTuning,
// learning is at most tuningLookInterval.
func (m MeetingConfig) VideoHintTiming() (learn, check time.Duration) {
	def := DefaultConfig().Meeting
	l, c := m.VideoHintLearnInterval, m.VideoHintCheckInterval
	if l <= 0 {
		l = def.VideoHintLearnInterval
	}
	if c <= 0 {
		c = def.VideoHintCheckInterval
	}
	if m.RecordForTuning && l > tuningLookInterval {
		l = tuningLookInterval
	}
	return time.Duration(l * float64(time.Second)), time.Duration(c * float64(time.Second))
}

// CalendarConfig holds calendar-integration settings. Off by default.
// See docs/calendar-integration-tech-brief.md for the design.
type CalendarConfig struct {
	Enabled                 bool     `toml:"enabled"`
	Providers               []string `toml:"providers"`                  // "ical", "plugin"; auto-populated when empty from the entries below
	MatchStartWindowMinutes int      `toml:"match_start_window_minutes"` // tolerance for session-start ↔ event-start
	MatchEndWindowBound     bool     `toml:"match_end_window_bound"`     // false = unbounded (meetings run long)
	MatchScoreThreshold     int      `toml:"match_score_threshold"`      // events below this are "no match"
	CacheTTLSeconds         int      `toml:"cache_ttl_seconds"`          // in-memory provider-result cache TTL
	// KeepDays is how many past days of calendar plug-ins' answers are
	// kept in the local cache (1–365, default 7): today−KeepDays is kept,
	// older days are removed daily.
	KeepDays int `toml:"keep_days"`
	// MyEmails are the calendar owner's own addresses: an ICS event's
	// ATTENDEE with one of them says how they answered the invite (a
	// declined event never matches on time alone). Optional.
	MyEmails            []string                  `toml:"my_emails,omitempty"`
	Jev                 JevConfig                 `toml:"jev"`
	ICal                []ICalConfig              `toml:"ical"`
	Plugins             []CalendarPluginConfig    `toml:"plugin,omitempty"`
	ParticipantResolver ParticipantResolverConfig `toml:"participant_resolver"`
}

// DefaultKeepDays is [calendar] keep_days when unset or out of range.
const DefaultKeepDays = 7

// CalendarPluginConfig is one calendar source plug-in: a [[calendar.plugin]]
// entry. Tomoe asks it for each day's events once a day and caches the
// answer locally (see docs/calendar.md). There are none by default.
//
//	[[calendar.plugin]]
//	name = "work"                  # runs tomoe-calendar-work
//	settings = { account = "me" }
type CalendarPluginConfig struct {
	// Name names the source in logs, in `tomoe calendar` and its cache
	// folder: letters, digits, '-' and '_'.
	Name string `toml:"name"`
	// Kind is "" or "command", which runs Command; any other is one an
	// embedding project registered (calendar.Register).
	Kind string `toml:"kind,omitempty"`
	// Command is the executable, a name or a path ("~/" allowed). Unset,
	// Tomoe runs tomoe-calendar-<name> from the plugins folder beside its
	// own executable, else from PATH. It gets each request on its
	// standard input, never as arguments.
	Command string `toml:"command,omitempty"`
	// TimeoutSeconds bounds one request (default 120).
	TimeoutSeconds int `toml:"timeout_seconds,omitempty"`
	// Settings are the plug-in's own, passed through with ${VAR} and
	// $(command) expanded when handed over (ExpandedSettings); the loaded
	// config keeps them as written.
	Settings map[string]any `toml:"settings,omitempty"`
	// RefetchOnMiss asks the plug-in for a day again, at most once an hour,
	// when a meeting recorded that day after the day was fetched matches
	// nothing (default true): it catches meetings added during the day.
	RefetchOnMiss *bool `toml:"refetch_on_miss,omitempty"`

	// unresolved is why a value of this entry couldn't be expanded (see
	// Unresolved), or nil.
	unresolved error
	// keyPath is the entry's key path ("calendar.plugin[work]"), set by Load.
	keyPath string
}

// Sources is the kinds of calendar source in use: Providers when it lists
// any, else every kind with entries ("ical" for [[calendar.ical]], "plugin"
// for [[calendar.plugin]]), so a user with entries needn't fill in a
// second knob. Worked out on use rather than at Load, so saving the config
// from the app doesn't freeze today's list into the file. Nil when
// calendar is off.
func (c CalendarConfig) Sources() []string {
	if !c.Enabled {
		return nil
	}
	if len(c.Providers) > 0 {
		return c.Providers
	}
	var out []string
	if len(c.ICal) > 0 {
		out = append(out, "ical")
	}
	if len(c.Plugins) > 0 {
		out = append(out, "plugin")
	}
	return out
}

// Refetches reports whether the entry refetches on a miss (RefetchOnMiss,
// true when unset).
func (p CalendarPluginConfig) Refetches() bool {
	return p.RefetchOnMiss == nil || *p.RefetchOnMiss
}

// JevConfig holds settings for optional Jev-based topic adjudication.
// Off by default. See internal/calendar/jev.go (Phase 2).
type JevConfig struct {
	Enabled                  bool   `toml:"enabled"`
	APIKey                   string `toml:"api_key"` // recommend $(pass show ...) via config expansion
	Model                    string `toml:"model"`
	TopicWeight              int    `toml:"topic_weight"`               // points contributed to the match score (0-100)
	TranscriptContextSeconds int    `toml:"transcript_context_seconds"` // how much of the transcript's start Jev sees

	// unresolved is why a value of this entry couldn't be expanded (see
	// Unresolved), or nil.
	unresolved error
}

// ICalConfig describes one ICS URL subscription. Multiple entries are
// fetched in parallel and their events pooled through the same matcher.
type ICalConfig struct {
	Name string `toml:"name"` // display name, e.g. "Personal", "Work"
	URL  string `toml:"url"`  // webcal:// or https:// ICS feed

	// unresolved is why a value of this entry couldn't be expanded (see
	// Unresolved), or nil.
	unresolved error
}

// ParticipantResolverConfig configures an out-of-process resolver Tomoe
// calls after every calendar match to enrich or replace the event's
// participant list. See internal/calendar/sock for the client and the
// documented request/response protocol; anyone can implement a compatible
// server in any language.
//
// Exactly one of SocketPath or URL must be set when Enabled is true.
type ParticipantResolverConfig struct {
	Enabled bool `toml:"enabled"`
	// SocketPath is the absolute path to a Unix domain socket the resolver
	// listens on. The client POSTs to this socket with an HTTP request.
	SocketPath string `toml:"socket_path"`
	// URL is a TCP HTTP endpoint (http:// or https://). Mutually exclusive
	// with SocketPath.
	URL string `toml:"url"`
	// Path is the HTTP request path the client POSTs to. Defaults to
	// "/resolve". Applies to both SocketPath and URL transports.
	Path string `toml:"path"`
	// AuthHeader is sent verbatim in the Authorization header, e.g.
	// "Bearer $(pass show tomoe-resolver-token)". Supports config expansion.
	AuthHeader string `toml:"auth_header"`
	// TimeoutSeconds bounds one resolver call. Default 10.
	TimeoutSeconds int `toml:"timeout_seconds"`

	// unresolved is why a value of this entry couldn't be expanded (see
	// Unresolved), or nil.
	unresolved error
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() *Config {
	return &Config{
		Hotkey: HotkeyConfig{
			Binding:        "Super+Shift+S",
			MeetingBinding: "Super+Shift+X",
		},
		Audio: AudioConfig{
			Device: "default",
		},
		Transcription: TranscriptionConfig{
			GPUEnabled:       true,
			GPUUnloadMinutes: 10,
			ModelPath:        ModelDir(),
			DecodingMethod:   "greedy_search",
			HotwordsScore:    1.5,
			MaxActivePaths:   4,
			// Off, as on main: two-pass is opt-in until it has been
			// tuned on real recordings (see `tomoe session replay`).
			TwoPass:   false,
			Model:     "auto",
			LiveModel: "auto",
		},
		Dictation: DictationConfig{
			API:          true,
			StartAtLogin: true,
		},
		Output: OutputConfig{
			AutoPaste:      true,
			Clipboard:      true,
			SilenceTimeout: 5.0,
		},
		Multilingual: MultilingualConfig{
			Enabled:     false,
			Languages:   []string{"en"},
			DefaultLang: "en",
		},
		Meeting: MeetingConfig{
			DefaultSources:          "both",
			SpeakerThreshold:        0.65,
			MaxSpeechDuration:       30.0,
			MinSilenceDuration:      0.5,
			MinSpeechLevelDB:        -50,
			MicLevelMarginDB:        20,
			TurnMode:                true,
			TurnMaxSeconds:          30,
			TurnMaxGap:              2,
			DecodePad:               0.25,
			TurnInterjection:        1,
			SplitAtHighlight:        true,
			HighlightShortLines:     true,
			LiveLabelsFromHighlight: true,
			DecodeAsync:             true,
			RoomSplitThreshold:      0.45,
			RoomSplitMerge:          0.7,
			VoiceProfileThreshold:   0.7,
			VoiceProfileMargin:      0.1,
			VoiceProfileMinMeetings: 2,
			SnapReadsToInvitees:     true,
			AutoSave:                true,
			AutoDetect:              true,
			SpeakerModel:            "auto",
			DiarizeDuringMeeting:    true,
			DiarizeStride:           2,
			DiarizeRecluster:        10,
			MinSpeakerWords:         20,
			MinSpeakerSeconds:       2,
			LiveFoldSmallSpeakers:   true,

			// The sticky-speaker and short-segment rules are off (margin
			// and duration 0), matching main's clustering, until they're
			// proven on real recordings. The windows only matter once a
			// rule is turned on; speaker.ExperimentalTuning has the values
			// tuned from live meetings.
			StickyGraceWindow:       3.0,
			StickyThresholdMargin:   0,
			MinAssignDuration:       0,
			ShortSegmentGraceWindow: 15.0,

			VideoHintLearnInterval: 1.0,
			VideoHintCheckInterval: 1.0,
		},
		Calendar: CalendarConfig{
			Enabled:                 false,
			MatchStartWindowMinutes: 15,
			MatchEndWindowBound:     false,
			MatchScoreThreshold:     40,
			CacheTTLSeconds:         300,
			KeepDays:                DefaultKeepDays,
			Jev: JevConfig{
				Enabled:                  false,
				TopicWeight:              40,
				TranscriptContextSeconds: 120,
			},
			ParticipantResolver: ParticipantResolverConfig{
				Enabled:        false,
				Path:           "/resolve",
				TimeoutSeconds: 10,
			},
		},
	}
}

// Path returns the default config file path (~/.config/tomoe/config.toml).
// Respects $XDG_CONFIG_HOME if set.
func Path() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.Getenv("HOME")
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "tomoe", "config.toml")
}

// ModelDir returns the default model storage directory (~/.local/share/tomoe/models/).
// Respects $XDG_DATA_HOME if set.
func ModelDir() string {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.Getenv("HOME")
		}
		dir = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dir, "tomoe", "models")
}

// SessionDir returns the session storage directory (~/.local/share/tomoe/sessions/).
func SessionDir() string {
	return filepath.Join(DataDir(), "sessions")
}

// HintAnalysisDir is where the hint timeline's "Save for analysis" puts
// looks (~/.local/share/tomoe/hint-analysis/): frames kept for working out
// why the ring or the name wasn't found. Local only.
func HintAnalysisDir() string {
	return filepath.Join(DataDir(), "hint-analysis")
}

// DataDir returns the base data directory (~/.local/share/tomoe/).
func DataDir() string {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.Getenv("HOME")
		}
		dir = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dir, "tomoe")
}

// LibDir returns the directory for additional shared libraries (~/.local/share/tomoe/lib/).
// Used for GPU provider .so files downloaded by `make install-gpu`.
func LibDir() string {
	return filepath.Join(DataDir(), "lib")
}

// Exists reports whether the config file exists at the default path.
func Exists() bool {
	_, err := os.Stat(Path())
	return err == nil
}

// Load reads and parses the config file at the given path.
// Starts from DefaultConfig so fields absent from the file retain their defaults.
// After unmarshaling, ${VAR} and $(cmd) references in string values are expanded
// (see expand.go).
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}

	cfg := DefaultConfig()
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	expandConfig(cfg)

	return cfg, nil
}

// Watch polls path's mtime every interval and calls onChange with a
// freshly reloaded Config whenever it changes -- the mechanism behind
// retuning live speaker-clustering/video-hint-timing behavior without
// a rebuild or even a relaunch (see MeetingConfig's doc comment).
// onChange is never called concurrently with itself, and never for
// the file's state as of when Watch was called (only for a real
// change made afterward). A reload that fails to parse is logged and
// skipped, leaving whatever's currently applied in place rather than
// falling back to defaults. Returns a stop func; safe to call more
// than once.
func Watch(path string, interval time.Duration, onChange func(*Config)) (stop func()) {
	var lastMod time.Time
	if info, err := os.Stat(path); err == nil {
		lastMod = info.ModTime()
	}

	done := make(chan struct{})
	var stopOnce sync.Once

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				info, err := os.Stat(path)
				if err != nil || !info.ModTime().After(lastMod) {
					continue
				}
				lastMod = info.ModTime()
				cfg, err := Load(path)
				if err != nil {
					fmt.Printf("config: reload of %s failed, keeping previous values: %v\n", path, err)
					continue
				}
				onChange(cfg)
			}
		}
	}()

	return func() { stopOnce.Do(func() { close(done) }) }
}

// Save writes the config to the given path, creating parent directories as needed.
// Any string values that were expanded from ${VAR} / $(cmd) references at Load
// time are restored to their original expressions before marshaling, so
// secrets are never round-tripped to disk in plain text.
func Save(cfg *Config, path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}

	restore := cfg.unexpandForWrite()
	defer restore()

	header := fmt.Sprintf("# Generated by tomoe auto-init on %s\n\n",
		time.Now().Format(time.RFC3339))

	data, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}

	content := []byte(header)
	content = append(content, data...)

	if err := os.WriteFile(path, content, 0o644); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}

	return nil
}

// LocalVoiceEngine is the built-in voice recognition engine's name (see
// MeetingConfig.VoiceRecognition).
const LocalVoiceEngine = "local"

// VoiceEngine is the voice recognition engine the settings pick: "" for
// none, else VoiceRecognition, where the older voice_profiles = true
// stands for "local" when voice_recognition isn't set.
func (m MeetingConfig) VoiceEngine() string {
	switch m.VoiceRecognition {
	case "none":
		return ""
	case "":
		if m.VoiceProfiles {
			return LocalVoiceEngine
		}
		return ""
	}
	return m.VoiceRecognition
}

// SetVoiceEngine picks a voice recognition engine ("" for none), keeping
// voice_profiles in step so a build that knows only that key agrees.
func (m *MeetingConfig) SetVoiceEngine(name string) {
	if name == "none" {
		name = ""
	}
	m.VoiceRecognition, m.VoiceProfiles = name, name == LocalVoiceEngine
}

// MeetingLanguages lists the languages a meeting can be recorded in:
// English, plus the chosen languages when multilingual is on.
func (c *Config) MeetingLanguages() []string {
	langs := []string{"en"}
	if c.Multilingual.Enabled {
		for _, l := range c.Multilingual.Languages {
			if !slices.Contains(langs, l) {
				langs = append(langs, l)
			}
		}
	}
	return langs
}

// Unresolved is why one of the entry's values couldn't be expanded (see
// Config.Unresolved), or nil: then the ICS feed isn't read.
func (c ICalConfig) Unresolved() error { return c.unresolved }

// Unresolved is why one of the entry's values couldn't be expanded (see
// Config.Unresolved), or nil: then the plug-in isn't run.
func (p CalendarPluginConfig) Unresolved() error { return p.unresolved }

// Unresolved is why the API key couldn't be expanded (see
// Config.Unresolved), or nil: then Jev isn't used.
func (j JevConfig) Unresolved() error { return j.unresolved }

// Unresolved is why one of the resolver's values couldn't be expanded (see
// Config.Unresolved), or nil: then the resolver isn't used.
func (r ParticipantResolverConfig) Unresolved() error { return r.unresolved }

// ExpandedSettings is the entry's settings with ${VAR} and $(command)
// expanded (see ExpandSettings), as the plug-in gets them.
func (p CalendarPluginConfig) ExpandedSettings() (map[string]any, error) {
	path := p.keyPath
	if path == "" {
		path = "calendar.plugin[" + p.Name + "]"
	}
	return ExpandSettings(p.Settings, path+".settings")
}
