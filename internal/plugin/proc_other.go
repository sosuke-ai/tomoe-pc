//go:build !unix

package plugin

import "os/exec"

// OwnProcessGroup leaves cmd as it is: a cancel kills the executable only.
func OwnProcessGroup(*exec.Cmd) {}
