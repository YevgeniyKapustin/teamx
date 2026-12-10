package spool

import (
	"errors"
	"os/exec"
	"syscall"
)

// Process creation flags (winbase.h).
const (
	detachedProcess        = 0x00000008 // no console: closing the agent's console does not end it
	createNewProcessGroup  = 0x00000200 // Ctrl+C/Ctrl+Break sent to the agent's group does not reach it
	createBreakawayFromJob = 0x01000000 // leave the agent's job object, which may kill its members on close
)

// startDetached starts bin with args with no console, in its own process group and outside
// the agent's job object. A job that forbids breaking away makes CreateProcess fail; the
// process then starts inside the job, which is still better than not at all.
func startDetached(bin string, args ...string) (*exec.Cmd, error) {
	start := func(flags uint32) (*exec.Cmd, error) {
		cmd := exec.Command(bin, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
		return cmd, cmd.Start()
	}
	cmd, err := start(detachedProcess | createNewProcessGroup | createBreakawayFromJob)
	if err != nil && errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		cmd, err = start(detachedProcess | createNewProcessGroup)
	}
	return cmd, err
}

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
	errorInvalidParameter          = syscall.Errno(87) // OpenProcess: no process with this id
)

// alive reports whether a process with this id is running (access denied: it exists, owned by
// another user).
func alive(pid int) bool {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, errorInvalidParameter)
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) != nil {
		return true
	}
	return code == stillActive
}
