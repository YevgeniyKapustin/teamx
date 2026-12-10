package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Go's RE2 \b is ASCII-only, so word boundaries are spelled out to work for Cyrillic too.
const nb = `(?:^|[^\p{L}\p{N}_])` // non-word char or start
const na = `(?:[^\p{L}\p{N}_]|$)` // non-word char or end

// decisionRx: a line starting with "Decision:" / "Решение:" (the format the digest asks for)
// or a sentence stating "we decided / agreed ...".
var decisionRx = regexp.MustCompile(
	`(?im)^[\s>*_#-]*(?:\*\*)?(?:decision|решение)(?:\*\*)?\s*:(?:\*\*)?\s*(.{15,})$` +
		`|^[^\n]*` + nb + `(?:we decided|we agreed|decided to|agreed to|решили|договорились)` + na + `[^\n]{10,}$`)

// decisionSkip: meta lines about recording decisions are not decisions themselves.
var decisionSkip = regexp.MustCompile(`(?i)team_remember|recorded|записан|«Decision: …»|"Decision: …"`)

var planRx = regexp.MustCompile(`(?is)` + nb + `(?:plan|план)\s*:\s*\n?(.+?)(?:\n\s*\n|$)`)

var wordRx = regexp.MustCompile(`[\p{L}\p{N}_]{3,}`)
var spaceRx = regexp.MustCompile(`\s+`)
var normRx = regexp.MustCompile("[`*_«»\"']")

// clip trims s and cuts it to n runes, marking the cut with an ellipsis.
func clip(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r", ""))
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// tail keeps the last n runes of s.
func tail(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}

func oneLine(s string, n int) string {
	return clip(spaceRx.ReplaceAllString(s, " "), n)
}

func norm(s string) string {
	return strings.TrimSpace(strings.ToLower(normRx.ReplaceAllString(s, "")))
}

func prefix(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// ago renders a duration relative to now.
func ago(now, t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	d := int(now.Sub(t).Seconds())
	switch {
	case d < 60:
		return fmt.Sprintf("%ds ago", max(d, 0))
	case d < 3600:
		return fmt.Sprintf("%d min ago", d/60)
	case d < 86400:
		return fmt.Sprintf("%d h ago", d/3600)
	}
	return fmt.Sprintf("%d d ago", d/86400)
}

// extractDecisions returns the decision lines found in an assistant message.
func extractDecisions(msg string) []string {
	var out []string
	for _, m := range decisionRx.FindAllString(msg, -1) {
		line := strings.Trim(strings.TrimSpace(m), " -*#>_")
		if line == "" || decisionSkip.MatchString(line) {
			continue
		}
		out = append(out, line)
	}
	return out
}

// planStop ends a plan at a decision line or a "Next:" line.
var planStop = regexp.MustCompile(`(?im)^[\s>*_#-]*(?:\*\*)?(?:decision|решение|next|далее)(?:\*\*)?\s*:`)

// extractPlan returns the plan block in a text, if any: up to a blank line, a decision line
// or a "Next:" line.
func extractPlan(text string) string {
	m := planRx.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	p := m[1]
	if loc := planStop.FindStringIndex(p); loc != nil {
		p = p[:loc[0]]
	}
	return strings.TrimSpace(p)
}

// indent prefixes every line after the first, for multi-line items in a list.
func indent(s, pad string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n"+pad)
}
