package spool

import (
	"os"
	"testing"
)

func TestAliveWindows(t *testing.T) {
	if !alive(os.Getpid()) {
		t.Fatal("the test process itself is reported dead")
	}
	cmd, err := startDetached(os.Args[0], "-test.run=^$")
	if err != nil {
		t.Fatalf("startDetached: %v", err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("detached child: %v", err)
	}
	if alive(pid) {
		t.Fatalf("exited process %d is reported alive", pid)
	}
}
