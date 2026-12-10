package client

import (
	"path/filepath"
	"testing"
)

// On Windows the config lives in %APPDATA% unless XDG_CONFIG_HOME says otherwise.
func TestConfigPathWindows(t *testing.T) {
	t.Setenv("TEAMX_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", `C:\Users\me\AppData\Roaming`)
	if got, want := ConfigPath(), filepath.Join(`C:\Users\me\AppData\Roaming`, "teamx", "config.json"); got != want {
		t.Fatalf("ConfigPath() = %q, want %q", got, want)
	}
	t.Setenv("APPDATA", "")
	t.Setenv("USERPROFILE", `C:\Users\me`)
	if got, want := ConfigPath(), filepath.Join(`C:\Users\me`, "AppData", "Roaming", "teamx", "config.json"); got != want {
		t.Fatalf("ConfigPath() without APPDATA = %q, want %q", got, want)
	}
}
