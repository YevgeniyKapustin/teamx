// Package cmdline renders the executable path that starts a hook command line written into an
// agent's configuration.
//
// On Unix every agent hands the line to a POSIX shell, so the path is single-quoted when needed.
// On Windows the same line may be run by very different interpreters: Claude Code uses Git Bash,
// or PowerShell when Git Bash is missing; Codex uses the session's shell (PowerShell, cmd.exe or
// Git Bash) and falls back to %COMSPEC% /C; Hermes splits the line itself (shlex, posix=False)
// and spawns it without a shell. No quoting means the same thing to all of them, so on Windows
// the path is written unquoted with forward slashes, which every one of them accepts. A path
// with spaces or shell characters is replaced with its 8.3 short name; when it has none the
// install fails with a clear message instead of writing a hook that cannot start.
package cmdline

import (
	"fmt"
	"runtime"
	"strings"
	"unicode"
)

// GOOS is the system the rendered command lines are for; tests replace it.
var GOOS = runtime.GOOS

// shortPath returns the 8.3 short form of an existing Windows path (the path itself elsewhere,
// or when the volume keeps no short names); tests replace it.
var shortPath = shortPathName

// Executable renders the absolute path of an executable as the first word of a hook command.
func Executable(path string) (string, error) {
	if GOOS != "windows" {
		return posixQuote(path), nil
	}
	if !windowsPlain(path) {
		if s := shortPath(path); windowsPlain(s) {
			path = s
		} else {
			return "", fmt.Errorf("the path %q contains spaces or shell characters and has no 8.3 short name, "+
				"so no hook command line can name it for every Windows shell; install teamx into a directory "+
				"without them (for example: $env:TEAMX_BIN_DIR='C:\\teamx' with install.ps1)", path)
		}
	}
	return strings.ReplaceAll(path, `\`, "/"), nil
}

// windowsPlain reports whether p means the same unquoted in Git Bash, PowerShell, cmd.exe and
// Python's shlex (posix=False): letters, digits and a few punctuation characters only.
func windowsPlain(p string) bool {
	if p == "" {
		return false
	}
	for _, r := range p {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
		case strings.ContainsRune(`\/:._-+~`, r):
		default:
			return false
		}
	}
	// "~" starts a home-directory expansion at the beginning of a word in bash and PowerShell
	return !strings.HasPrefix(p, "~")
}

// posixQuote quotes s for a POSIX shell when it contains anything but safe characters.
func posixQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '/' || r == '.' || r == '-' || r == '_' || r == '+' || r == ':' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
