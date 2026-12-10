package hermes

import (
	"path/filepath"
	"testing"
)

// Without HERMES_HOME, Hermes on Windows keeps its home in %LOCALAPPDATA%\hermes.
func TestHermesHomeWindows(t *testing.T) {
	t.Setenv("HERMES_HOME", "")
	t.Setenv("LOCALAPPDATA", `C:\Users\me\AppData\Local`)
	if got, want := hermesHome(), filepath.Join(`C:\Users\me\AppData\Local`, "hermes"); got != want {
		t.Fatalf("hermesHome() = %q, want %q", got, want)
	}
}

func TestURIPathWindows(t *testing.T) {
	if got, want := uriPath(`C:\Users\me\AppData\Local\hermes\state.db`), "/C:/Users/me/AppData/Local/hermes/state.db"; got != want {
		t.Fatalf("uriPath = %q, want %q", got, want)
	}
}
