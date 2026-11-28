//go:build unix

package publish

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup runs cmd in a process group of its own, so a timeout or
// cancel kills whatever the executable started too (a script's
// interpreter, its helpers), not just the executable.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
