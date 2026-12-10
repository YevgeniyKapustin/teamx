package spool

import (
	"path/filepath"
	"testing"
)

// On Windows the spool lives in %LOCALAPPDATA% unless XDG_STATE_HOME says otherwise.
func TestDirWindows(t *testing.T) {
	t.Setenv("TEAMX_SPOOL", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LOCALAPPDATA", `C:\Users\me\AppData\Local`)
	if got, want := Dir(), filepath.Join(`C:\Users\me\AppData\Local`, "teamx", "spool"); got != want {
		t.Fatalf("Dir() = %q, want %q", got, want)
	}
}
