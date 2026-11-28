package publish

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// executable is Tomoe's own executable; a variable so tests can move it.
var executable = os.Executable

// FindPlugin is the executable of the plug-in a [[publish]] entry with no
// command names: tomoe-<name> in a plugins folder beside Tomoe's own
// executable (where the Linux tarball and Tomoe.app's Contents/MacOS ship
// it), else beside the executable, else on PATH.
func FindPlugin(name string) (string, error) {
	file := "tomoe-" + name
	var dirs []string
	if exe, err := executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
		if real, err := filepath.EvalSymlinks(exe); err == nil && filepath.Dir(real) != dirs[0] {
			dirs = append(dirs, filepath.Dir(real))
		}
	}
	var looked []string
	for _, dir := range dirs {
		for _, path := range []string{filepath.Join(dir, "plugins", file), filepath.Join(dir, file)} {
			if isExecutable(path) {
				return path, nil
			}
			looked = append(looked, path)
		}
	}
	if path, err := exec.LookPath(file); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("no command is set and %s isn't installed: looked in %s and on PATH", file, strings.Join(looked, ", "))
}

// isExecutable reports whether path is a regular file someone may run.
func isExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}
