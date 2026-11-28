//go:build !unix

package plugin

import (
	"os/exec"
	"time"
)

// OwnProcessGroup leaves cmd as it is: a cancel kills the executable only,
// at once.
func OwnProcessGroup(cmd *exec.Cmd) {
	cmd.WaitDelay = KillGrace + 2*time.Second
}
