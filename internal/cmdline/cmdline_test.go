package cmdline

import (
	"strings"
	"testing"
)

func TestExecutablePOSIX(t *testing.T) {
	defer func(g string) { GOOS = g }(GOOS)
	GOOS = "linux"
	for in, want := range map[string]string{
		"/usr/local/bin/teamx":  "/usr/local/bin/teamx",
		"/home/a b/bin/teamx":   "'/home/a b/bin/teamx'",
		"/home/it's/teamx":      `'/home/it'\''s/teamx'`,
		`/home/me/C:\odd\teamx`: `'/home/me/C:\odd\teamx'`,
	} {
		got, err := Executable(in)
		if err != nil || got != want {
			t.Errorf("Executable(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestExecutableWindows(t *testing.T) {
	defer func(g string, s func(string) string) { GOOS, shortPath = g, s }(GOOS, shortPath)
	GOOS = "windows"
	shortPath = func(p string) string {
		if p == `C:\Users\John Smith\AppData\Local\Programs\teamx\teamx.exe` {
			return `C:\Users\JOHNSM~1\AppData\Local\Programs\teamx\teamx.exe`
		}
		return p
	}
	for in, want := range map[string]string{
		`C:\Users\me\AppData\Local\Programs\teamx\teamx.exe`:         "C:/Users/me/AppData/Local/Programs/teamx/teamx.exe",
		`C:\Users\Вячеслав\bin\teamx.exe`:                            "C:/Users/Вячеслав/bin/teamx.exe",
		`C:\Users\John Smith\AppData\Local\Programs\teamx\teamx.exe`: "C:/Users/JOHNSM~1/AppData/Local/Programs/teamx/teamx.exe",
		`\\server\share\teamx.exe`:                                   "//server/share/teamx.exe",
	} {
		got, err := Executable(in)
		if err != nil || got != want {
			t.Errorf("Executable(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{`C:\Program Files\teamx\teamx.exe`, `C:\a&b\teamx.exe`, `C:\100%\teamx.exe`, `C:\it's\teamx.exe`, ""} {
		if got, err := Executable(in); err == nil {
			t.Errorf("Executable(%q) = %q, want an error", in, got)
		} else if in != "" && !strings.Contains(err.Error(), "TEAMX_BIN_DIR") {
			t.Errorf("error %q does not say how to fix it", err)
		}
	}
}
