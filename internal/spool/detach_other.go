//go:build !unix && !windows

package spool

import "os/exec"

func startDetached(bin string, args ...string) (*exec.Cmd, error) {
	cmd := exec.Command(bin, args...)
	return cmd, cmd.Start()
}

// alive cannot check other processes here: a claim is never taken for orphaned.
func alive(int) bool { return true }
