package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/sosuke-ai/tomoe-pc/internal/control"
)

var toggleLang string

// toggleCmd is what a desktop shortcut runs where the daemon can't grab
// the key itself (GNOME on Wayland; see `tomoe setup wayland`).
var toggleCmd = &cobra.Command{
	Use:       "toggle dictation|meeting",
	Short:     "Start or stop dictation or meeting recording in the running daemon",
	Long:      "Start or stop dictation or a meeting recording in the running daemon, as its hotkey does. Desktop shortcuts run this where the daemon can't grab keys itself (GNOME on Wayland: see `tomoe setup wayland`).",
	Args:      cobra.ExactArgs(1),
	ValidArgs: []string{"dictation", "meeting"},
	RunE: func(cmd *cobra.Command, args []string) error {
		c := control.Command{Verb: "toggle", Target: args[0], Lang: toggleLang}
		if _, err := control.Parse(c.Verb + " " + c.Target); err != nil {
			return err
		}
		if err := control.Send(control.SocketPath(), c); err != nil {
			return fmt.Errorf("toggle %s: %w", c.Target, err)
		}
		return nil
	},
}

func init() {
	toggleCmd.Flags().StringVar(&toggleLang, "lang", "", "language to start in (default: the daemon's default language)")
	rootCmd.AddCommand(toggleCmd)
}
