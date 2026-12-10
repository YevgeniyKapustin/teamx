package ident

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNormalizeRemote(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:Enyonee/TeamX.git":                  "github.com/enyonee/teamx",
		"https://github.com/enyonee/teamx":                  "github.com/enyonee/teamx",
		"https://user:secret@github.com/enyonee/teamx.git/": "github.com/enyonee/teamx",
		"ssh://git@git.example.com:2222/group/sub/repo.git": "git.example.com/group/sub/repo",
		"git.example.com:group/repo":                        "git.example.com/group/repo",
		"/srv/git/project.git":                              "project",
		"file:///srv/git/project.git":                       "project",
		"../sibling":                                        "sibling",
		`C:\src\Project.git`:                                "project",
		"C:/src/project":                                    "project",
		"file:///C:/src/project.git":                        "project",
		`..\sibling\`:                                       "sibling",
		"":                                                  "",
	} {
		if got := NormalizeRemote(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestFromGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "feature-x")
	run("config", "user.name", "Carol")
	run("config", "user.email", "Carol@Example.com")
	t.Setenv("TEAMX_USER_NAME", "")
	t.Setenv("TEAMX_USER_EMAIL", "")
	t.Setenv("TEAMX_REPO", "")
	t.Setenv("TEAMX_TASK", "")
	t.Setenv("TEAMX_HOST", "box1")
	if r := Repo(dir); r != filepath.Base(dir) {
		t.Fatalf("repo without origin: %q", r)
	}
	run("remote", "add", "origin", "git@github.com:acme/App.git")
	a := Actor(dir, "claude")
	if a.Name != "Carol" || a.Key() != "carol@example.com" || a.Host != "box1" || a.Agent != "claude" {
		t.Fatalf("%+v", a)
	}
	if r := Repo(dir); r != "github.com/acme/app" {
		t.Fatal(r)
	}
	if tk := Task(dir); tk != "feature-x" {
		t.Fatal(tk)
	}
	t.Setenv("TEAMX_REPO", "override")
	if Repo(dir) != "override" {
		t.Fatal("override")
	}
	_ = os.Remove(dir)
}
