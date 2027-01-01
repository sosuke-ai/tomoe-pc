package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/schollz/progressbar/v3"

	"github.com/sosuke-ai/tomoe-pc/internal/appinit"
	"github.com/sosuke-ai/tomoe-pc/internal/audio"
	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/daemon"
	"github.com/sosuke-ai/tomoe-pc/internal/gpu"
	"github.com/sosuke-ai/tomoe-pc/internal/hotkey"
	"github.com/sosuke-ai/tomoe-pc/internal/meeting"
	"github.com/sosuke-ai/tomoe-pc/internal/models"
	"github.com/sosuke-ai/tomoe-pc/internal/platform"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
	"github.com/sosuke-ai/tomoe-pc/internal/speaker"
	"github.com/sosuke-ai/tomoe-pc/internal/transcribe"
)

// cliDownloadProgress returns a models.ProgressFunc that drives one
// terminal progress bar per download step -- a new step name (the
// previous one having finished) starts a fresh bar, since Content-Length
// (and so each step's total) is only known once its own request starts.
func cliDownloadProgress() models.ProgressFunc {
	var bar *progressbar.ProgressBar
	var curStep string
	return func(step string, downloaded, total int64) {
		if step != curStep {
			curStep = step
			bar = progressbar.DefaultBytes(total, step)
		}
		_ = bar.Set64(downloaded)
	}
}

func main() {
	// Re-exec with LD_LIBRARY_PATH if GPU libraries are installed.
	// Must happen before any cgo/sherpa-onnx code loads.
	config.EnsureGPULibs()

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

var rootCmd = &cobra.Command{
	Use:   "tomoe",
	Short: "Local-first speech-to-text for Linux",
	Long:  "Tomoe captures microphone audio, transcribes locally using Parakeet TDT via sherpa-onnx, and delivers text to clipboard.",
	RunE:  runStart,
}

func init() {
	rootCmd.AddCommand(startCmd)
	rootCmd.AddCommand(initCmd)
	rootCmd.AddCommand(statusCmd)
	rootCmd.AddCommand(configCmd)
	rootCmd.AddCommand(modelCmd)
	rootCmd.AddCommand(sessionCmd)
	rootCmd.AddCommand(transcribeCmd)
	rootCmd.AddCommand(devicesCmd)
	rootCmd.AddCommand(stopCmd)
	rootCmd.AddCommand(versionCmd)
}

// startCmd is an alias for the root command.
var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the daemon (alias for running tomoe with no arguments)",
	RunE:  runStart,
}

func runStart(cmd *cobra.Command, args []string) error {
	// Check if already running
	if daemon.IsRunning() {
		if os.Getenv("INVOCATION_ID") != "" {
			// Started at login by systemd (tomoe.service) while a daemon
			// started some other way runs: nothing to do, and not a
			// failure for systemd to retry.
			fmt.Printf("Daemon already running (PID %d); not starting another.\n", daemon.ReadPID())
			return nil
		}
		return fmt.Errorf("daemon already running (PID %d)", daemon.ReadPID())
	}

	// Same init flow tomoe-gui runs on every launch: generates
	// config.toml on a true first run, and downloads any model that
	// isn't already present (a no-op check for everything else).
	result, err := appinit.EnsureInitialized(cliDownloadProgress())
	if err != nil {
		return fmt.Errorf("initializing: %w", err)
	}
	cfg, status := result.Config, result.ModelStatus
	if !status.Ready() {
		return fmt.Errorf("model download did not complete (run 'tomoe model download' to retry)")
	}

	// Create transcription engines (multilingual if configured)
	engines, err := transcribe.NewEngineSetFromConfig(transcribe.Config{
		EncoderPath:    status.EncoderPath,
		DecoderPath:    status.DecoderPath,
		JoinerPath:     status.JoinerPath,
		TokensPath:     status.TokensPath,
		VADPath:        status.VADPath,
		UseGPU:         cfg.Transcription.GPUEnabled,
		DecodingMethod: cfg.Transcription.DecodingMethod,
		MaxActivePaths: cfg.Transcription.MaxActivePaths,
		HotwordsFile:   cfg.Transcription.HotwordsFile,
		HotwordsScore:  cfg.Transcription.HotwordsScore,
		Model:          cfg.Transcription.Model,
		GPUIdle:        time.Duration(cfg.Transcription.GPUUnloadMinutes) * time.Minute,
	}, status, &cfg.Multilingual)
	if err != nil {
		return fmt.Errorf("creating transcription engine: %w", err)
	}
	defer engines.Close()

	// Create platform services
	svc, err := platform.New(cfg)
	if err != nil {
		return fmt.Errorf("initializing platform services: %w", err)
	}
	defer svc.Close()

	// Set up meeting mode dependencies (optional — non-fatal if any fail)
	opts := &daemon.MeetingOpts{
		ModelStatus: status,
		Store:       session.NewStore(config.SessionDir()),
		Calendar:    icalendar.New(cfg.Calendar, os.Stdout),
	}

	// Create meeting hotkey
	meetingBinding := cfg.Hotkey.MeetingBinding
	if meetingBinding == "" {
		meetingBinding = "Super+Shift+X"
	}
	if mhk, err := hotkey.NewListener(meetingBinding); err == nil {
		opts.MeetingHotkey = mhk
	} else {
		fmt.Fprintf(os.Stderr, "Warning: meeting hotkey %q: %v\n", meetingBinding, err)
	}

	// Load the speaker model each meeting language uses (optional — only
	// if downloaded; see models.ResolveSpeakerModel)
	embedders := speaker.NewEmbedderSet()
	for _, lang := range cfg.MeetingLanguages() {
		if m, path, _ := status.SpeakerModelFor(cfg.Meeting.SpeakerModel, lang); status.SpeakerModelReady(m) {
			if _, err := embedders.Get(path); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: speaker model %s: %v\n", m.Name, err)
			}
		}
	}
	if embedders.Len() > 0 {
		opts.Embedders = embedders
		threshold := speaker.DefaultThreshold
		if cfg.Meeting.SpeakerThreshold > 0 {
			threshold = cfg.Meeting.SpeakerThreshold
		}
		tracker := speaker.NewTracker(threshold)
		tracker.SetTuning(speaker.TuningFromSeconds(
			cfg.Meeting.SpeakerThreshold,
			cfg.Meeting.StickyGraceWindow,
			cfg.Meeting.StickyThresholdMargin,
			cfg.Meeting.MinAssignDuration,
			cfg.Meeting.ShortSegmentGraceWindow,
		))
		opts.Tracker = tracker
		defer embedders.Close()

		// Watch config.toml so clustering tuning can be retuned
		// live -- no rebuild, no relaunch. See MeetingConfig's doc
		// comment for why this exists.
		stopConfigWatch := config.Watch(config.Path(), 2*time.Second, func(newCfg *config.Config) {
			tracker.SetTuning(speaker.TuningFromSeconds(
				newCfg.Meeting.SpeakerThreshold,
				newCfg.Meeting.StickyGraceWindow,
				newCfg.Meeting.StickyThresholdMargin,
				newCfg.Meeting.MinAssignDuration,
				newCfg.Meeting.ShortSegmentGraceWindow,
			))
			fmt.Printf("config: reloaded speaker clustering tuning: %+v\n", tracker.Tuning())
		})
		defer stopConfigWatch()
	}

	// Create meeting auto-detector (optional)
	if cfg.Meeting.AutoDetect {
		opts.Detector = meeting.NewDetector()
	}

	// Create the realtime streaming engine (optional — only if the
	// English streaming model is downloaded; see internal/live's
	// two-pass pipeline). Sessions fall back to single-pass without it.
	if status.EnglishStreamingReady && cfg.Transcription.TwoPass {
		streamingEngine, err := transcribe.NewStreamingEngine(transcribe.StreamingConfig{
			EncoderPath: status.EnglishStreamingEncoderPath,
			DecoderPath: status.EnglishStreamingDecoderPath,
			JoinerPath:  status.EnglishStreamingJoinerPath,
			TokensPath:  status.EnglishStreamingTokensPath,
			ModelType:   status.EnglishStreamingModelType,
		})
		if err == nil {
			opts.StreamingEngine = streamingEngine
			defer streamingEngine.Close()
		} else {
			fmt.Fprintf(os.Stderr, "Warning: failed to load English streaming model: %v (live transcription will use single-pass mode)\n", err)
		}
	}

	// Run daemon
	d := daemon.New(cfg, engines, svc, opts)
	d.Version = Version
	d.VADPath = status.VADPath
	return d.Run(context.Background())
}

var stopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Stop the running daemon",
	RunE: func(cmd *cobra.Command, args []string) error {
		if !daemon.IsRunning() {
			fmt.Println("Daemon is not running.")
			return nil
		}
		if err := daemon.StopRemote(); err != nil {
			return fmt.Errorf("stopping daemon: %w", err)
		}
		fmt.Println("Stop signal sent to daemon.")
		return nil
	},
}

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Detect system, generate config, and download model",
	RunE:  runInit,
}

func runInit(cmd *cobra.Command, args []string) error {
	fmt.Println("=== Tomoe Auto-Init ===")
	fmt.Println()

	configExisted := config.Exists()

	// Same init flow tomoe-gui runs on every launch (see appinit):
	// generates config.toml only if one doesn't exist yet -- re-running
	// `tomoe init` must not silently reset an already-customized config
	// back to defaults -- and downloads any model that isn't already
	// present.
	result, err := appinit.EnsureInitialized(cliDownloadProgress())
	if err != nil {
		return err
	}

	fmt.Println("GPU:")
	fmt.Println(result.GPU)
	fmt.Println()

	fmt.Printf("Display server: %s\n", displayServerName())
	fmt.Println()

	if configExisted {
		fmt.Printf("Config already present, left unchanged: %s\n", config.Path())
	} else {
		fmt.Printf("Config written to: %s\n", config.Path())
	}
	fmt.Println()

	fmt.Println(result.ModelStatus)
	fmt.Println()

	fmt.Println("=== Init complete ===")
	return nil
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show daemon status, system info, model info, and GPU detection",
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Println("=== Tomoe Status ===")
		fmt.Println()

		// GPU
		gpuInfo := gpu.Detect()
		fmt.Println(gpuInfo)
		fmt.Println()

		// Config
		cfgPath := config.Path()
		if config.Exists() {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}
			// Printed as written: a value a ${VAR} or $(command) fetched
			// isn't shown.
			shown := cfg.AsWritten()
			fmt.Printf("Config: %s\n", cfgPath)
			fmt.Printf("  Hotkey:      %s\n", shown.Hotkey.Binding)
			fmt.Printf("  Audio:       %s\n", shown.Audio.Device)
			fmt.Printf("  Runs on:     %s\n", runsOn(shown.Transcription.GPUEnabled))
			fmt.Printf("  Model path:  %s\n", shown.Transcription.ModelPath)
			fmt.Printf("  Clipboard:   %v\n", shown.Output.Clipboard)
			fmt.Printf("  Auto-paste:  %v\n", shown.Output.AutoPaste)
			if shown.Multilingual.Enabled {
				fmt.Printf("  Multilingual: enabled (languages: %v, default: %s)\n",
					shown.Multilingual.Languages, shown.Multilingual.DefaultLang)
			}
			if shown.Transcription.DecodingMethod == "modified_beam_search" {
				fmt.Printf("  Hotwords:    %s (score: %.1f)\n",
					shown.Transcription.HotwordsFile, shown.Transcription.HotwordsScore)
			}
			cfg.CheckSettings() // plug-ins' settings, as handing them over would
			calendarShown := cfg.Calendar
			calendarShown.Plugins = append([]config.CalendarPluginConfig(nil), cfg.Calendar.Plugins...)
			for i := range calendarShown.Plugins {
				if i < len(shown.Calendar.Plugins) {
					calendarShown.Plugins[i].Command = shown.Calendar.Plugins[i].Command // as written
				}
			}
			for _, line := range icalendar.Describe(calendarShown, nil) {
				fmt.Printf("  %s\n", line)
			}
			for _, line := range cfg.Unresolved().Lines() {
				fmt.Printf("  Unexpanded:  %s (what uses it is off)\n", line)
			}
		} else {
			fmt.Printf("Config: not found (run 'tomoe init')\n")
		}
		fmt.Println()

		// Models
		mgr := models.NewManager(config.ModelDir()).WithLiveModel(liveModelSetting())
		modelStatus := mgr.Check()
		fmt.Println(modelStatus)
		fmt.Println()

		// Audio devices
		devices, err := audio.ListDevices()
		if err != nil {
			fmt.Printf("Audio: error listing devices (%v)\n", err)
		} else if len(devices) == 0 {
			fmt.Println("Audio: no capture devices found")
		} else {
			fmt.Printf("Audio: %d capture device(s)\n", len(devices))
			for _, d := range devices {
				def := ""
				if d.IsDefault {
					def = " *"
				}
				fmt.Printf("  - %s%s\n", d.Name, def)
			}
		}
		fmt.Println()

		// Display server
		fmt.Printf("Display: %s\n", displayServerName())
		fmt.Println()

		// Daemon
		if daemon.IsRunning() {
			fmt.Printf("Daemon: running (PID %d)\n", daemon.ReadPID())
		} else {
			fmt.Println("Daemon: not running")
		}

		return nil
	},
}

var modelCmd = &cobra.Command{
	Use:   "model",
	Short: "Manage transcription models",
}

func init() {
	modelCmd.AddCommand(modelDownloadCmd)
	modelCmd.AddCommand(modelStatusCmd)
}

var modelDownloadCmd = &cobra.Command{
	Use:   "download",
	Short: "Download or re-download models (multilingual models auto-download when enabled in config)",
	RunE: func(cmd *cobra.Command, args []string) error {
		force, _ := cmd.Flags().GetBool("force")
		multilingual, _ := cmd.Flags().GetBool("multilingual")
		mgr := models.NewManager(config.ModelDir()).WithLiveModel(liveModelSetting())

		if err := mgr.Download(force, cliDownloadProgress()); err != nil {
			return err
		}

		// Download multilingual models if enabled in config or explicitly
		// requested, and the streaming model if two-pass is on or
		// --streaming asks for it.
		streaming, _ := cmd.Flags().GetBool("streaming")
		speakerCfg := config.DefaultConfig()
		if config.Exists() {
			if cfg, err := config.Load(config.Path()); err == nil {
				multilingual = multilingual || cfg.Multilingual.Enabled
				streaming = streaming || cfg.Transcription.TwoPass
				speakerCfg = cfg
			}
		}
		if err := mgr.DownloadSpeakerModels(speakerCfg.Meeting.SpeakerModel, speakerCfg.MeetingLanguages(), force, cliDownloadProgress()); err != nil {
			return err
		}
		if err := mgr.DownloadASRModels(speakerCfg.Transcription.Model, speakerCfg.MeetingLanguages(), force, cliDownloadProgress()); err != nil {
			return err
		}
		if speakerCfg.Meeting.VideoHintsOn() {
			if err := mgr.DownloadOCRModels(force, cliDownloadProgress()); err != nil {
				return err
			}
		}
		if streaming {
			if err := mgr.DownloadEnglishStreaming(force, cliDownloadProgress()); err != nil {
				return err
			}
		}

		if multilingual {
			fmt.Println("\nDownloading multilingual models...")
			if err := mgr.DownloadMultilingual(force, cliDownloadProgress()); err != nil {
				return err
			}
		}

		return nil
	},
}

func init() {
	modelDownloadCmd.Flags().Bool("force", false, "Force re-download even if models exist")
	modelDownloadCmd.Flags().Bool("multilingual", false, "Download language identification and Bengali models (auto-detected from config)")
	modelDownloadCmd.Flags().Bool("streaming", false, "Download the English streaming model two-pass uses (auto-detected from config)")
}

var modelStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show downloaded model info and integrity check",
	RunE: func(cmd *cobra.Command, args []string) error {
		mgr := models.NewManager(config.ModelDir()).WithLiveModel(liveModelSetting())
		status := mgr.Check()
		fmt.Println(status)
		return nil
	},
}

var transcribeCmd = &cobra.Command{
	Use:   "transcribe <file>",
	Short: "Transcribe an audio file (WAV, FLAC, OGG, MP3) with speaker identification",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		filePath := args[0]
		asJSON, _ := cmd.Flags().GetBool("json")
		noSpeakers, _ := cmd.Flags().GetBool("no-speakers")
		// With --json, stdout carries only the JSON: everything printed
		// while loading and transcribing goes to stderr.
		var jsonOut io.Writer
		if asJSON {
			out, err := stdoutForJSON()
			if err != nil {
				return err
			}
			defer func() { _ = out.Close() }()
			jsonOut = out
		}

		if !transcribe.IsSupportedFormat(filePath) {
			return fmt.Errorf("unsupported audio format: %s (supported: .wav, .flac, .ogg, .mp3, .m4a)", filePath)
		}

		if _, err := os.Stat(filePath); os.IsNotExist(err) {
			return fmt.Errorf("file not found: %s", filePath)
		}

		// Load config or use defaults
		var cfg *config.Config
		if config.Exists() {
			var err error
			cfg, err = config.Load(config.Path())
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}
		} else {
			cfg = config.DefaultConfig()
		}

		// Check model status
		mgr := models.NewManager(cfg.Transcription.ModelPath).WithLiveModel(cfg.Transcription.LiveModel)
		status := mgr.Check()
		if !status.Ready() {
			return fmt.Errorf("models not downloaded (run 'tomoe init' or 'tomoe model download')")
		}

		useGPU := cfg.Transcription.GPUEnabled

		// Create transcription engines (multilingual if configured)
		engines, err := transcribe.NewEngineSetFromConfig(transcribe.Config{
			EncoderPath:    status.EncoderPath,
			DecoderPath:    status.DecoderPath,
			JoinerPath:     status.JoinerPath,
			TokensPath:     status.TokensPath,
			VADPath:        status.VADPath,
			UseGPU:         useGPU,
			DecodingMethod: cfg.Transcription.DecodingMethod,
			MaxActivePaths: cfg.Transcription.MaxActivePaths,
			HotwordsFile:   cfg.Transcription.HotwordsFile,
			HotwordsScore:  cfg.Transcription.HotwordsScore,
			Model:          cfg.Transcription.Model,
		}, status, &cfg.Multilingual)
		if err != nil {
			return fmt.Errorf("creating transcription engine: %w", err)
		}
		defer engines.Close()

		engine := engines.Default()

		// If diarization models are available, transcribe with speaker labels
		if status.DiarizationReady() && !noSpeakers {
			return transcribeWithSpeakers(engine, filePath, status, cfg.Meeting.SpeakerModel, useGPU, jsonOut)
		}

		// Plain transcription without speaker identification
		result, err := engine.TranscribeFile(filePath)
		if err != nil {
			return fmt.Errorf("transcription failed: %w", err)
		}

		if jsonOut != nil {
			out := fileTranscript{Text: result.Text, Language: result.Language, Duration: ms(result.Duration), Segments: []fileSegment{}}
			if out.Language == "" {
				out.Language = engines.DefaultLang()
			}
			for _, sg := range result.Segments {
				out.Segments = append(out.Segments, fileSegment{Start: ms(sg.Start), End: ms(sg.End), Text: sg.Text})
			}
			return writeJSON(jsonOut, out)
		}

		if result.Text == "" {
			fmt.Println("(no speech detected)")
			return nil
		}

		fmt.Println(result.Text)

		if lang := result.Language; lang != "" {
			fmt.Fprintf(os.Stderr, "Language: %s | Duration: %.1fs\n", lang, result.Duration)
		} else {
			fmt.Fprintf(os.Stderr, "Duration: %.1fs\n", result.Duration)
		}

		return nil
	},
}

func init() {
	transcribeCmd.Flags().Bool("json", false, `Print {"text","language","duration","segments":[{"start","end","text","speaker"}]} instead of text`)
	transcribeCmd.Flags().Bool("no-speakers", false, "Don't identify speakers: one transcript, as dictation gives")
}

// fileTranscript is `tomoe transcribe --json`'s output: the dictation
// API's response (internal/sttapi), plus each segment's speaker when
// speakers are identified.
type fileTranscript struct {
	Text     string        `json:"text"`
	Language string        `json:"language"`
	Duration float64       `json:"duration"`
	Segments []fileSegment `json:"segments"`
}

type fileSegment struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Text    string  `json:"text"`
	Speaker string  `json:"speaker,omitempty"`
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// ms rounds seconds to milliseconds.
func ms(s float64) float64 { return math.Round(s*1000) / 1000 }

// runsOn says what models loaded now would run on, and why not the GPU.
func runsOn(gpuEnabled bool) string {
	if !gpuEnabled {
		return "CPU (gpu_enabled is false)"
	}
	if ok, why := gpu.Usable(); !ok {
		return "CPU: " + why
	}
	return "GPU"
}

// transcribeWithSpeakers runs diarization then transcribes each speaker segment.
func transcribeWithSpeakers(engine transcribe.Engine, filePath string, status *models.Status, speakerModel string, useGPU bool, jsonOut io.Writer) error {
	// Decode audio to float32 for diarization
	samples, err := session.DecodeToFloat32(filePath)
	if err != nil {
		return fmt.Errorf("decoding audio: %w", err)
	}

	duration := float64(len(samples)) / 16000.0
	fmt.Fprintf(os.Stderr, "Identifying speakers in %.1fs of audio...\n", duration)

	// Run diarization (the default engine is English)
	sm, smPath, _ := status.SpeakerModelFor(speakerModel, "en")
	diarSegments, speakerMap, err := session.Diarize(samples, session.DiarizeConfig{
		SegmentationModelPath: status.SpeakerSegmentationPath,
		EmbeddingModelPath:    smPath,
		Threshold:             float32(sm.DiarizeThreshold),
		MergeThreshold:        sm.DiarizeMerge,
		UseGPU:                useGPU,
	})
	if err != nil {
		return fmt.Errorf("diarization failed: %w", err)
	}

	out := fileTranscript{Language: "en", Duration: ms(duration), Segments: []fileSegment{}}
	if len(diarSegments) == 0 {
		if jsonOut != nil {
			return writeJSON(jsonOut, out)
		}
		fmt.Println("(no speech detected)")
		return nil
	}

	fmt.Fprintf(os.Stderr, "Found %d speakers, transcribing...\n", len(speakerMap))

	// Transcribe each diarization segment
	for _, ds := range diarSegments {
		startIdx := int(ds.Start * 16000)
		endIdx := int(ds.End * 16000)
		if startIdx < 0 {
			startIdx = 0
		}
		if endIdx > len(samples) {
			endIdx = len(samples)
		}
		if startIdx >= endIdx {
			continue
		}

		segSamples := samples[startIdx:endIdx]
		result, err := engine.TranscribeDirect(segSamples)
		if err != nil || result.Text == "" {
			continue
		}

		label := speakerMap[ds.Speaker]
		if jsonOut != nil {
			out.Segments = append(out.Segments, fileSegment{Start: ms(ds.Start), End: ms(ds.End), Text: result.Text, Speaker: label})
			continue
		}
		fmt.Printf("[%s] %s: %s\n", formatTimestamp(ds.Start), label, result.Text)
	}

	if jsonOut != nil {
		texts := make([]string, len(out.Segments))
		for i, sg := range out.Segments {
			texts[i] = sg.Text
		}
		out.Text = strings.Join(texts, " ")
		return writeJSON(jsonOut, out)
	}
	fmt.Fprintf(os.Stderr, "Duration: %.1fs\n", duration)
	return nil
}

func formatTimestamp(seconds float64) string {
	m := int(seconds) / 60
	s := int(seconds) % 60
	return fmt.Sprintf("%02d:%02d", m, s)
}

var devicesCmd = &cobra.Command{
	Use:   "devices",
	Short: "List audio input devices",
	RunE: func(cmd *cobra.Command, args []string) error {
		devices, err := audio.ListDevices()
		if err != nil {
			return fmt.Errorf("listing audio devices: %w", err)
		}

		if len(devices) == 0 {
			fmt.Println("No audio capture devices found.")
			return nil
		}

		for _, d := range devices {
			def := ""
			if d.IsDefault {
				def = " (default)"
			}
			fmt.Printf("  %s%s\n", d.Name, def)
		}
		return nil
	},
}

// Version is set at build time via -ldflags.
var Version = "dev"

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the version",
	Run: func(cmd *cobra.Command, args []string) {
		fmt.Printf("tomoe %s\n", Version)
	},
}

var sessionCmd = &cobra.Command{
	Use:   "session",
	Short: "Manage recorded sessions",
}

func init() {
	sessionRetranscribeCmd.Flags().BoolP("verbose", "v", false, "Print processing details")
	sessionCmd.AddCommand(sessionRetranscribeCmd)
	sessionCmd.AddCommand(sessionListCmd)
}

var sessionRetranscribeCmd = &cobra.Command{
	Use:   "re-transcribe <session-id>",
	Short: "Re-process a session's audio: re-transcribe and identify speakers",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		mgr := models.NewManager(config.ModelDir()).WithLiveModel(liveModelSetting())
		status := mgr.Check()
		if !status.Ready() {
			return fmt.Errorf("transcription models not downloaded (run 'tomoe model download')")
		}
		if !status.DiarizationReady() {
			return fmt.Errorf("diarization models not downloaded (run 'tomoe model download')")
		}

		verbose, _ := cmd.Flags().GetBool("verbose")
		if verbose {
			fmt.Println(gpu.Detect())
		}

		store := session.NewStore(config.SessionDir())
		sess, err := store.Load(args[0])
		if err != nil {
			return fmt.Errorf("loading session: %w", err)
		}

		if sess.AudioPath == "" {
			return fmt.Errorf("session %q has no recorded audio", sess.Title)
		}

		// Step 1: Diarize to identify speakers
		fmt.Printf("Identifying speakers in %q...\n", sess.Title)
		cfg, err := config.Load(config.Path())
		if err != nil {
			cfg = config.DefaultConfig()
		}
		// The new text may settle a calendar match the old one couldn't.
		rematch := func() { icalendar.New(cfg.Calendar, os.Stdout).Rematch(context.Background(), sess) }
		if cfg.Meeting.DiarizeDuringMeeting {
			// As a meeting recorded today is: Tomoe's own diarizer, its
			// fingerprints saved so the meeting can teach voice profiles
			// and be rediarized later. diarize_during_meeting = false
			// keeps the previous pass below.
			done, err := retranscribeWithDiarizer(cfg, status, store, sess)
			if err != nil {
				return err
			}
			if done {
				rematch()
				return nil
			}
		}
		sm, smPath, _ := status.SpeakerModelFor(cfg.Meeting.SpeakerModel, sess.Language)
		count, err := session.ReidentifyByDiarization(sess, session.DiarizeConfig{
			SegmentationModelPath: status.SpeakerSegmentationPath,
			EmbeddingModelPath:    smPath,
			Threshold:             float32(sm.DiarizeThreshold),
			MergeThreshold:        sm.DiarizeMerge,
			UseGPU:                cfg.Transcription.GPUEnabled,
			Verbose:               verbose,
		})
		if err != nil {
			return fmt.Errorf("diarization failed: %w", err)
		}

		if err := store.Save(sess); err != nil {
			return fmt.Errorf("saving session: %w", err)
		}
		rematch()

		fmt.Printf("Done: identified speakers for %d segments.\n", count)
		return nil
	},
}

var sessionListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all saved sessions",
	RunE: func(cmd *cobra.Command, args []string) error {
		store := session.NewStore(config.SessionDir())
		sessions, err := store.List()
		if err != nil {
			return fmt.Errorf("listing sessions: %w", err)
		}
		if len(sessions) == 0 {
			fmt.Println("No sessions found.")
			return nil
		}

		matches := icalendar.DefaultStore()
		for _, sess := range sessions {
			title, _ := icalendar.SessionTitle(sess, store, matches)
			fmt.Printf("  %s  %s  (%d segments, %.0fs)\n",
				sess.ID, title, len(sess.Segments), sess.Duration)
		}
		return nil
	},
}

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Print current configuration",
	RunE: func(cmd *cobra.Command, args []string) error {
		return printConfig(cmd.OutOrStdout())
	},
}

// printConfig prints config.toml as written: ${VAR} and $(command) as the
// file has them, never what they fetch. Then the ones that couldn't be
// expanded, if any.
func printConfig(w io.Writer) error {
	cfgPath := config.Path()
	if !config.Exists() {
		_, err := fmt.Fprintln(w, "No config file found. Run 'tomoe init' to generate one.")
		return err
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return fmt.Errorf("reading config: %w", err)
	}
	_, _ = fmt.Fprint(w, string(data))
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil // the file is printed; what's wrong with it isn't this command's to say
	}
	cfg.CheckSettings()
	if len(cfg.Unresolved()) == 0 {
		return nil
	}
	_, _ = fmt.Fprintln(w, "\n# These values couldn't be expanded; what uses each is off:")
	for _, line := range cfg.Unresolved().Lines() {
		_, _ = fmt.Fprintf(w, "#   %s\n", line)
	}
	return nil
}

// displayServerName is the session type for status output: X11/Wayland
// from XDG_SESSION_TYPE on Linux, "macOS" on macOS (no such variable
// there), "unknown" when neither says.
func displayServerName() string {
	if ds := os.Getenv("XDG_SESSION_TYPE"); ds != "" {
		return ds
	}
	if runtime.GOOS == "darwin" {
		return "macOS"
	}
	return "unknown"
}

// liveModelSetting is the configured live model (live_model), for commands
// that otherwise don't load the config; "" (the default) if it can't be read.
func liveModelSetting() string {
	cfg, err := config.Load(config.Path())
	if err != nil {
		return ""
	}
	return cfg.Transcription.LiveModel
}
