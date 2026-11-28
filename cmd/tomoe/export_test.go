package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sosuke-ai/tomoe-pc/internal/config"
)

func TestSessionExport(t *testing.T) {
	older, _ := publishHome(t)
	cfg := config.DefaultConfig()
	cfg.Output.YourName = "Robin Vale"
	if err := config.Save(cfg, config.Path()); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := exportSession(&out, older[:6], "vtt"); err != nil {
		t.Fatal(err)
	}
	want := "WEBVTT\n\nNOTE\nTitle: Retro\nStart: 2026-11-02T00:00:00Z\n\n00:00:01.000 --> 00:00:02.000\n<v Robin Vale>Line A</v>\n\n"
	if out.String() != want {
		t.Errorf("vtt export:\n%q\nwant\n%q", out.String(), want)
	}
	for _, f := range []string{"markdown", "text", "srt"} {
		out.Reset()
		if err := exportSession(&out, older, f); err != nil || !strings.Contains(out.String(), "Line A") {
			t.Errorf("%s export: %v\n%s", f, err, out.String())
		}
	}
	if err := exportSession(&out, older, "docx"); err == nil {
		t.Error("an unknown format should be an error")
	}
}
