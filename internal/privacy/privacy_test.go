package privacy

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/enyonee/teamx/internal/client"
)

func TestWhy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TEAMX_PRIVATE", "")
	cfg := client.Config{
		PrivateRepos: []string{"github.com/me/diary", "gitlab.com/secret/*"},
		PrivatePaths: []string{"~/notes", "=~"},
	}
	cases := []struct {
		name, cwd, repo string
		env             string
		private         bool
	}{
		{"default is public", filepath.Join(home, "code/app"), "github.com/acme/app", "", false},
		{"env on", "/x", "r", "1", true},
		{"env off", "/x", "r", "0", false},
		{"repo exact", "/x", "github.com/me/diary", "", true},
		{"repo exact case", "/x", "GitHub.com/Me/Diary", "", true},
		{"repo glob", "/x", "gitlab.com/secret/a/b", "", true},
		{"repo other", "/x", "gitlab.com/open/a", "", false},
		{"path below", filepath.Join(home, "notes/2026/jan"), "r", "", true},
		{"path itself", filepath.Join(home, "notes"), "r", "", true},
		{"path sibling prefix", filepath.Join(home, "notes-public"), "r", "", false},
		{"exact home itself", home, "vyacheslav", "", true},
		{"exact home does not cover subdirs", filepath.Join(home, "code/app"), "r", "", false},
	}
	for _, c := range cases {
		t.Setenv("TEAMX_PRIVATE", c.env)
		if got := why(c.cwd, c.repo, cfg) != ""; got != c.private {
			t.Errorf("%s: private=%v, want %v", c.name, got, c.private)
		}
	}
}

func TestSymlinkedPath(t *testing.T) {
	t.Setenv("TEAMX_PRIVATE", "")
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	cfg := client.Config{PrivatePaths: []string{real}}
	if why(filepath.Join(link, "sub"), "r", cfg) == "" {
		t.Error("a path through a symlink must match its real directory")
	}
}
