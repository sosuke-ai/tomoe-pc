//go:build !unix

package publish

import "os/exec"

// ownProcessGroup leaves cmd as it is: a cancel kills the executable only.
func ownProcessGroup(*exec.Cmd) {}
