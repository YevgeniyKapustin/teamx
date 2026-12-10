// Package privacy decides whether a session is private: it may read the team's context but
// publishes nothing about itself. Decided on the client; the server knows nothing about it.
//
// A session is private when TEAMX_PRIVATE is 1/true/yes/on, or its repository matches an
// entry of private_repos, or its working directory lies under an entry of private_paths
// (client config file). By default nothing is private.
package privacy

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/enyonee/teamx/internal/client"
)

// Why is the reason a session is private, or "" when it is not.
func Why(cwd, repo string) string {
	return why(cwd, repo, client.LoadConfig())
}

// Is reports whether the session is private.
func Is(cwd, repo string) bool { return Why(cwd, repo) != "" }

func why(cwd, repo string, cfg client.Config) string {
	switch strings.ToLower(os.Getenv("TEAMX_PRIVATE")) {
	case "1", "true", "yes", "on":
		return "TEAMX_PRIVATE is set"
	}
	repo = strings.ToLower(strings.TrimSpace(repo))
	for _, pat := range cfg.PrivateRepos {
		if pat = strings.ToLower(strings.TrimSpace(pat)); pat != "" && globMatch(pat, repo) {
			return "repository " + repo + " matches private_repos entry " + pat
		}
	}
	if cwd != "" {
		for _, pat := range cfg.PrivatePaths {
			if pathMatch(pat, cwd) {
				return "directory " + cwd + " matches private_paths entry " + pat
			}
		}
	}
	return ""
}

// globMatch: `*` matches any run of characters (slashes included), `?` one character.
func globMatch(pat, s string) bool {
	var b strings.Builder
	b.WriteString("^")
	for _, r := range pat {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	return err == nil && re.MatchString(s)
}

func expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return filepath.Clean(p)
}

// pathMatch: pat is a directory (glob allowed) and cwd is it or lies below it; with a leading
// `=` only the directory itself matches. Symlinks are resolved on both sides when possible.
func pathMatch(pat, cwd string) bool {
	pat = strings.TrimSpace(pat)
	exact := strings.HasPrefix(pat, "=")
	pat = strings.TrimSpace(strings.TrimPrefix(pat, "="))
	if pat == "" {
		return false
	}
	pat = expand(pat)
	cwds := []string{filepath.Clean(cwd)}
	if r, err := filepath.EvalSymlinks(cwd); err == nil && r != cwds[0] {
		cwds = append(cwds, r)
	}
	pats := []string{pat}
	if !strings.ContainsAny(pat, "*?") {
		if r, err := filepath.EvalSymlinks(pat); err == nil && r != pat {
			pats = append(pats, r)
		}
	}
	for _, c := range cwds {
		for _, p := range pats {
			if globMatch(p, c) {
				return true
			}
			if exact {
				continue
			}
			for d := filepath.Dir(c); d != c && d != "/" && d != "."; c, d = d, filepath.Dir(d) {
				if globMatch(p, d) {
					return true
				}
			}
		}
	}
	return false
}
