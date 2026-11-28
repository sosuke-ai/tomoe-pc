//go:build unix

package plugin

import (
	"os/exec"
	"syscall"
	"time"
)

// OwnProcessGroup runs cmd in a process group of its own and makes a
// timeout or cancel stop the whole group gracefully: SIGTERM first, so a
// plug-in can cancel remote work it started (an agent run, say), then
// SIGKILL once KillGrace has passed for whatever is still running, the
// executable's own children included.
func OwnProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	grace := KillGrace
	cmd.Cancel = func() error {
		pgid := -cmd.Process.Pid
		// Not stopped when Wait returns: a child that ignored SIGTERM may
		// outlive the executable. Once the whole group is gone this finds
		// no one (ESRCH).
		time.AfterFunc(grace, func() { _ = syscall.Kill(pgid, syscall.SIGKILL) })
		return syscall.Kill(pgid, syscall.SIGTERM)
	}
	// Wait gives up on the output a little after the SIGKILL.
	cmd.WaitDelay = grace + 2*time.Second
}
