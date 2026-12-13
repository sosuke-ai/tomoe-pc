//go:build linux

package gnome

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestAccel(t *testing.T) {
	for in, want := range map[string]string{
		"Super+Shift+S": "<Super><Shift>s",
		"Ctrl+Alt+1":    "<Control><Alt>1",
		"Super+F9":      "<Super>F9",
		"Super+space":   "<Super>space",
		"Ctrl+Left":     "<Control>Left",
	} {
		got, err := Accel(in)
		if err != nil || got != want {
			t.Errorf("Accel(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := Accel("Super+"); err == nil {
		t.Error("Accel accepted a binding with no key")
	}
}

func TestSameAccel(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"<Super><Shift>s", "<Shift><Super>S", true},
		{"<Primary>v", "<Control>v", true},
		{"<Super><Shift>s", "<Super><Shift>space", false},
		{"<Super>s", "<Super><Shift>s", false},
		{"", "", false},
	} {
		if got := sameAccel(tc.a, tc.b); got != tc.want {
			t.Errorf("sameAccel(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}

func TestStrv(t *testing.T) {
	for in, want := range map[string][]string{
		"@as []":            nil,
		"['/a/', '/b/']":    {"/a/", "/b/"},
		`['it\'s', "x"]`:    {"it's", "x"},
		"'<Super><Shift>s'": {"<Super><Shift>s"},
		"['<Shift><Super>space', '<Shift>XF86Keyboard']": {"<Shift><Super>space", "<Shift>XF86Keyboard"},
	} {
		if got := parseStrv(in); !reflect.DeepEqual(got, want) {
			t.Errorf("parseStrv(%q) = %q, want %q", in, got, want)
		}
	}
	v := []string{"/org/x/", `a'b\c`}
	if got := parseStrv(formatStrv(v)); !reflect.DeepEqual(got, v) {
		t.Errorf("round trip = %q", got)
	}
	if formatStrv(nil) != "@as []" {
		t.Error("empty array")
	}
}

func TestExtensionFilesEmbedded(t *testing.T) {
	for _, f := range []string{"metadata.json", "extension.js"} {
		if _, err := extensionFiles.ReadFile("extension/" + ExtensionUUID + "/" + f); err != nil {
			t.Errorf("%s not embedded: %v", f, err)
		}
	}
	b, _ := extensionFiles.ReadFile("extension/" + ExtensionUUID + "/metadata.json")
	var meta struct {
		UUID   string   `json:"uuid"`
		Shells []string `json:"shell-version"`
	}
	if err := json.Unmarshal(b, &meta); err != nil || meta.UUID != ExtensionUUID {
		t.Fatalf("metadata: %+v %v", meta, err)
	}
	if meta.Shells[0] != "46" {
		t.Errorf("shell-version = %v, want 46 first", meta.Shells)
	}
}
