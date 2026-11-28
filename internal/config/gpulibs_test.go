package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGPULibsMatch(t *testing.T) {
	write := func(t *testing.T, version string) string {
		dir := t.TempDir()
		if version != "" {
			if err := os.WriteFile(filepath.Join(dir, GPULibsVersionFile), []byte(version+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	for _, tc := range []struct {
		name, have, want string
		ok               bool
		why              string
	}{
		{"same release", "v1.13.8", "v1.13.8", true, ""},
		{"older libraries", "v1.12.28", "v1.13.8", false, "sherpa-onnx v1.12.28; this build needs v1.13.8"},
		{"no version file (installed before it was written)", "", "v1.13.8", false, "don't say which"},
		{"build without version info", "v1.13.8", "", false, "doesn't record"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, why := gpuLibsMatch(write(t, tc.have), tc.want)
			if ok != tc.ok || !strings.Contains(why, tc.why) {
				t.Errorf("gpuLibsMatch = %v, %q; want %v and a reason containing %q", ok, why, tc.ok, tc.why)
			}
		})
	}
}
