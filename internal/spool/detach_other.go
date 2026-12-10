//go:build !unix

package spool

import "os/exec"

func detach(*exec.Cmd) {}

// alive cannot check other processes here: a claim is never taken for orphaned.
func alive(int) bool { return true }
