//go:build unix

package spool

import (
	"os/exec"
	"syscall"
)

// startDetached starts bin with args in a new session, so the agent's signal to the hook's
// process group does not reach it.
func startDetached(bin string, args ...string) (*exec.Cmd, error) {
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, cmd.Start()
}

// alive reports whether a process with this id exists (EPERM: it exists, owned by another user).
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
