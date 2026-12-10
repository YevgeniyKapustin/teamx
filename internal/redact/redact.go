// Package redact scrubs credentials from text.
//
// Applied on the client (before anything leaves the machine) and again on the server
// (defense in depth). Patterns are intentionally greedy: a false positive costs a few
// characters of context, a false negative leaks a credential to the whole team.
package redact

import (
	"regexp"
	"strings"
)

type rule struct {
	rx   *regexp.Regexp
	repl string
	// need: the rule can only match text containing one of these literals (in the folded
	// text when fold is set). Checking them first skips most regex scans, which dominate the
	// server's CPU time on long texts.
	need []string
	fold bool
	// then, when set, must also hold right after an occurrence of a needed literal.
	then func(hay string, end int) bool
}

// isSpace: the characters of RE2's \s.
func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r' }

// isKeyChar: [A-Za-z0-9_\-] in folded text.
func isKeyChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// spaceFollows: "bearer <token>" needs whitespace after the keyword.
func spaceFollows(hay string, end int) bool { return end < len(hay) && isSpace(hay[end]) }

// assignFollows: "<key name> : value" / "<key name>=value" after the keyword; the key may
// be quoted, also in escaped JSON ("key": / \"key\":).
func assignFollows(hay string, end int) bool {
	for end < len(hay) && isKeyChar(hay[end]) {
		end++
	}
	if end < len(hay) && hay[end] == '\\' {
		end++
	}
	if end < len(hay) && (hay[end] == '"' || hay[end] == '\'') {
		end++
	}
	for end < len(hay) && isSpace(hay[end]) {
		end++
	}
	return end < len(hay) && (hay[end] == ':' || hay[end] == '=')
}

// secretFlagFollows: after "--", a flag name ending in a secret word, then whitespace.
func secretFlagFollows(hay string, end int) bool {
	start := end
	for end < len(hay) && isKeyChar(hay[end]) {
		end++
	}
	if !spaceFollows(hay, end) {
		return false
	}
	name := hay[start:end]
	for _, w := range secretFlagWords {
		if strings.HasSuffix(name, w) && (len(name) == len(w) || name[len(name)-len(w)-1] == '_' || name[len(name)-len(w)-1] == '-') {
			return true
		}
	}
	return false
}

var secretFlagWords = []string{"password", "passwd", "pass", "pwd", "secret", "token", "apikey", "api_key", "api-key"}

var rules = []rule{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`), "[REDACTED:private-key]", []string{"-----BEGIN "}, false, nil},
	{regexp.MustCompile(`glpat-[A-Za-z0-9_\-]{10,}`), "[REDACTED:gitlab-token]", []string{"glpat-"}, false, nil},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), "[REDACTED:github-token]", []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"}, false, nil},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`), "[REDACTED:github-token]", []string{"github_pat_"}, false, nil},
	{regexp.MustCompile(`\bsk-(?:ant-|proj-|or-)?[A-Za-z0-9_\-]{16,}`), "[REDACTED:api-key]", []string{"sk-"}, false, nil},
	{regexp.MustCompile(`\b[sr]k_(?:live|test)_[A-Za-z0-9]{16,}`), "[REDACTED:stripe-key]", []string{"k_live_", "k_test_"}, false, nil},
	{regexp.MustCompile(`\bnpm_[A-Za-z0-9]{30,}`), "[REDACTED:npm-token]", []string{"npm_"}, false, nil},
	{regexp.MustCompile(`\bhf_[A-Za-z0-9]{30,}`), "[REDACTED:huggingface-token]", []string{"hf_"}, false, nil},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9\-]{10,}`), "[REDACTED:slack-token]", []string{"xox"}, false, nil},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), "[REDACTED:aws-key]", []string{"AKIA", "ASIA"}, false, nil},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{30,}`), "[REDACTED:google-key]", []string{"AIza"}, false, nil},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{5,}`), "[REDACTED:jwt]", []string{"eyJ"}, false, nil},
	{regexp.MustCompile(`(?i)\b(bearer|token|basic)\s+[A-Za-z0-9._\-+/=]{16,}`), "${1} [REDACTED]", []string{"bearer", "token", "basic"}, true, spaceFollows},
	{regexp.MustCompile(`://[^/\s:@]+:[^@\s/]+@`), "://[REDACTED]@", []string{"://"}, false, nil},
	// KEY=value / key: value where the key name looks secret (also DB_PASSWORD=, X_API_KEY: ...)
	// (also quoted keys: "password": "...", \"api_key\":\"...\")
	{regexp.MustCompile(`(?i)\b([A-Za-z0-9_\-]*(?:password|passwd|pwd|secret|token|api[_\-]?key|access[_\-]?key` +
		`|private[_\-]?key|credential|auth)[A-Za-z0-9_\-]*)(\\?["']?\s*[:=]\s*)(\\?["']?)[^\s"'` + "`" + `,;]{6,}`), "${1}${2}${3}[REDACTED]",
		[]string{"password", "passwd", "pwd", "secret", "token", "api", "access", "private", "credential", "auth"}, true,
		assignFollows},
	// command-line flags whose name ends in a secret word: --password X, --db-pass 'X', --api-key X
	{regexp.MustCompile(`(?i)((?:^|\s)--(?:[A-Za-z0-9_\-]*[_\-])?(?:password|passwd|pass|pwd|secret|token|api[_\-]?key))(\s+)(["']?)` +
		`[^\s"'` + "`" + `,;]{6,}`), "${1}${2}${3}[REDACTED]",
		[]string{"--"}, true, secretFlagFollows},
	// MySQL / MariaDB clients take the password glued to -p (-psecret); -p is case-sensitive
	// there (-P is the port) and only these commands are matched
	{regexp.MustCompile(`(?i:\b(mysql|mysqldump|mysqladmin|mariadb|mariadb-dump|mariadb-admin)\b)([^\n]*?\s-p)(["']?)` +
		`[^\s"'` + "`" + `,;]{3,}`), "${1}${2}${3}[REDACTED]", []string{"mysql", "mariadb"}, true, nil},
	// paths into per-user config directories usually point at credential files
	{regexp.MustCompile(`/(?:home|Users)/[^/\s]+/\.config/[^\s"'` + "`" + `)\]]*`), "[config-path]", []string{"/.config/"}, false, nil},
	{regexp.MustCompile(`~/\.config/[^\s"'` + "`" + `)\]]*`), "[config-path]", []string{"~/.config/"}, false, nil},
}

// String returns s with every recognised credential replaced by a marker.
func String(s string) string {
	if s == "" {
		return s
	}
	folded := ""
	for _, r := range rules {
		hay := s
		if r.fold {
			if folded == "" {
				folded = fold(s)
			}
			hay = folded
		}
		if !mayMatch(hay, r.need, r.then) {
			continue
		}
		s = r.rx.ReplaceAllString(s, r.repl)
		folded = ""
	}
	return s
}

// fold lower-cases s the way (?i) matching sees ASCII letters: besides upper case, only the
// Kelvin sign (lower-cased to k by ToLower) and the long s fold onto ASCII letters.
func fold(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "\u017f", "s")
}

func mayMatch(s string, subs []string, then func(string, int) bool) bool {
	for _, sub := range subs {
		for off := 0; ; {
			i := strings.Index(s[off:], sub)
			if i < 0 {
				break
			}
			end := off + i + len(sub)
			if then == nil || then(s, end) {
				return true
			}
			off = off + i + 1
		}
	}
	return false
}

// Any scrubs every string inside a decoded JSON value.
func Any(v any) any {
	switch x := v.(type) {
	case string:
		return String(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = Any(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = Any(val)
		}
		return out
	default:
		return v
	}
}
