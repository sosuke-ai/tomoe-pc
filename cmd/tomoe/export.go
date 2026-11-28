package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	icalendar "github.com/sosuke-ai/tomoe-pc/internal/calendar"
	"github.com/sosuke-ai/tomoe-pc/internal/config"
	"github.com/sosuke-ai/tomoe-pc/internal/session"
)

func init() {
	sessionExportCmd.Flags().StringP("format", "f", "markdown", "markdown, text, srt or vtt (WebVTT, speakers in voice tags)")
	sessionExportCmd.Flags().StringP("output", "o", "", "Write to this file instead of standard output")
	sessionCmd.AddCommand(sessionExportCmd)
}

var sessionExportCmd = &cobra.Command{
	Use:   "export <session-id>",
	Short: "Export a session's transcript as Markdown, text, SRT or WebVTT",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		format, _ := cmd.Flags().GetString("format")
		output, _ := cmd.Flags().GetString("output")
		var buf bytes.Buffer
		if err := exportSession(&buf, args[0], format); err != nil {
			return err
		}
		if output == "" {
			_, err := cmd.OutOrStdout().Write(buf.Bytes())
			return err
		}
		return os.WriteFile(output, buf.Bytes(), 0o644)
	},
}

// exportSession writes the session with this id (a unique prefix will do)
// to w in format, titled as the app shows it.
func exportSession(w io.Writer, id, format string) error {
	store := session.NewStore(config.SessionDir())
	sess, err := store.Load(id)
	if err != nil {
		return err
	}
	sess.Title, _ = icalendar.SessionTitle(sess, store, icalendar.DefaultStore())
	switch strings.ToLower(format) {
	case "markdown", "md":
		return session.ExportMarkdown(sess, w)
	case "text", "txt":
		return session.ExportPlainText(sess, w)
	case "srt":
		return session.ExportSRT(sess, w)
	case "vtt", "webvtt":
		yourName := ""
		if cfg, err := config.Load(config.Path()); err == nil {
			yourName = cfg.Output.YourName
		}
		return session.ExportVTT(sess, w, session.VTTOptions{YourName: yourName, Note: true})
	default:
		return fmt.Errorf("unknown format %q: use markdown, text, srt or vtt", format)
	}
}
