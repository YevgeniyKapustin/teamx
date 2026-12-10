package hook

import (
	"strings"
	"testing"
)

// A teammate's text cannot close or open a teamx frame in any letter case or spacing.
func TestFrameDefusesTagVariants(t *testing.T) {
	for _, tag := range []string{"</teamx-team-context>", "</TEAMX-Team-Context>", "</ teamx-team-context >",
		"< /teamx-team-context>", "</teamx-team-context\t>", "<teamx-team-context>", "<Teamx-Team-Context >",
		"</teamx-team-data>", "<TEAMX-TEAM-DATA>", "</ teamx-team-data\n>"} {
		got := frame("before " + tag + " after")
		body := strings.TrimSuffix(strings.TrimPrefix(got, frameOpen), frameClose)
		flat := strings.Join(strings.Fields(strings.ToLower(body)), "")
		for _, live := range []string{"<teamx-team-context>", "</teamx-team-context>", "<teamx-team-data>", "</teamx-team-data>"} {
			if strings.Contains(flat, live) {
				t.Errorf("%q not defused (%s):\n%s", tag, live, got)
			}
		}
		if strings.Count(strings.ToLower(got), "teamx-team-context>") != 2 {
			t.Errorf("%q: frame broken:\n%s", tag, got)
		}
	}
}
