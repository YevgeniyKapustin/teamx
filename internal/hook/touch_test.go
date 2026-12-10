package hook_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/enyonee/teamx/internal/api"
	"github.com/enyonee/teamx/internal/client"
	"github.com/enyonee/teamx/internal/core"
	"github.com/enyonee/teamx/internal/server"
	"github.com/enyonee/teamx/internal/spool"
	"github.com/enyonee/teamx/internal/testpg"
)

// gitRepo makes a git work tree with one commit on branch main.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=x@y", "-c", "user.name=x", "commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	d, _ := filepath.EvalSymlinks(dir)
	return d
}

// The hook turns paths into repository-relative ones and sends one touch per repository;
// files outside any repository and outside the session directory are dropped.
func TestTouchPathsNormalised(t *testing.T) {
	var mu sync.Mutex
	var got []api.Event
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev api.Event
		_ = json.NewDecoder(r.Body).Decode(&ev)
		mu.Lock()
		got = append(got, ev)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"context":""}`))
	}))
	defer srv.Close()
	c := &client.Client{URL: srv.URL, HTTP: srv.Client()}
	t.Setenv("TEAMX_SPOOL", t.TempDir())
	t.Setenv("TEAMX_REPO", "")
	t.Setenv("TEAMX_TASK", "")
	t.Setenv("TEAMX", "")
	as(t, "Alice", "alice@example.com")
	r1, r2 := gitRepo(t), gitRepo(t)
	_ = os.MkdirAll(filepath.Join(r1, "internal"), 0o755)
	patch := "*** Begin Patch\n*** Update File: internal/x.go\n*** Add File: " + filepath.Join(r2, "pkg", "new.go") +
		"\n*** Update File: ../../../../../outside.txt\n*** End Patch"
	runAgent(t, c, "codex", "PostToolUse", map[string]any{"session_id": "s1", "cwd": filepath.Join(r1, "internal", ".."),
		"tool_name": "apply_patch", "tool_input": map[string]any{"command": patch}})
	if len(got) != 2 {
		t.Fatalf("events: %+v", got)
	}
	if got[0].Type != api.Touch || !reflect.DeepEqual(got[0].Paths, []string{"internal/x.go"}) || got[0].Repo != filepath.Base(r1) ||
		got[0].Task != "main" || got[0].Cwd != r1 {
		t.Fatalf("first repository: %+v", got[0])
	}
	if !reflect.DeepEqual(got[1].Paths, []string{"pkg/new.go"}) || got[1].Repo != filepath.Base(r2) {
		t.Fatalf("second repository: %+v", got[1])
	}
	got = nil
	if out, _ := run(t, c, "PostToolUse", map[string]any{"session_id": "s1", "cwd": r1, "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": "/"}}); out != "" || len(got) != 0 {
		t.Fatalf("root path sent: %+v", got)
	}
}

// Two people edit the same file through their agents: each person is told once, the agent of
// the second one at once (PostToolUse), the first one on the next prompt.
func TestTouchOverlapEndToEnd(t *testing.T) {
	pool := testpg.Pool(t)
	srv := httptest.NewServer(server.Handler(core.New(pool, core.Config{}), pool.Ping, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()
	c := &client.Client{URL: srv.URL, HTTP: srv.Client()}
	t.Setenv("TEAMX_SPOOL", t.TempDir())
	t.Setenv("TEAMX_REPO", "github.com/acme/overlap")
	t.Setenv("TEAMX_TASK", "")
	t.Setenv("TEAMX", "")
	repo := gitRepo(t)
	as(t, "Alexey", "alexey@example.com")
	run(t, c, "SessionStart", map[string]any{"session_id": "alexey-1", "cwd": repo, "source": "startup"})
	out, _ := run(t, c, "PostToolUse", map[string]any{"session_id": "alexey-1", "cwd": repo, "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": filepath.Join(repo, "internal", "x.go")}})
	if out != "" {
		t.Fatalf("no overlap yet: %s", out)
	}
	as(t, "Bob", "bob@example.com")
	run(t, c, "SessionStart", map[string]any{"session_id": "bob-1", "cwd": repo, "source": "startup"})
	out, _ = runAgent(t, c, "codex", "PostToolUse", map[string]any{"session_id": "bob-1", "cwd": repo, "tool_name": "apply_patch",
		"tool_input": map[string]any{"command": "*** Begin Patch\n*** Update File: internal/x.go\n*** End Patch"}})
	msg, ctx := systemMessage(t, out), additional(t, out)
	if !strings.Contains(msg, "teamx: overlap: Alexey (session alexey-1, task main) is changing internal/x.go") {
		t.Fatalf("bob notice: %q", msg)
	}
	if !strings.Contains(ctx, "<teamx-team-context>") || !strings.Contains(ctx, "Overlaps with teammates' live sessions") {
		t.Fatalf("bob context: %q", ctx)
	}
	as(t, "Alexey", "alexey@example.com")
	out, _ = run(t, c, "UserPromptSubmit", map[string]any{"session_id": "alexey-1", "cwd": repo, "prompt": "go on"})
	if msg := systemMessage(t, out); !strings.Contains(msg, "Bob (session bob-1, task main) is changing internal/x.go") {
		t.Fatalf("alexey notice: %q", msg)
	}
	out, _ = run(t, c, "UserPromptSubmit", map[string]any{"session_id": "alexey-1", "cwd": repo, "prompt": "go on"})
	if msg := systemMessage(t, out); msg != "" {
		t.Fatalf("repeated: %q", msg)
	}
}

// An unreachable server does not lose touches: they wait in the spool, marked as late.
func TestTouchSpooledWhenServerDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c := &client.Client{URL: url, HTTP: http.DefaultClient}
	dir := t.TempDir()
	t.Setenv("TEAMX_SPOOL", dir)
	t.Setenv("TEAMX_REPO", "r")
	t.Setenv("TEAMX", "")
	as(t, "Alice", "alice@example.com")
	repo := gitRepo(t)
	for _, f := range []string{"a.go", "b.go"} { // the second hook runs inside the skip window
		if _, errs := run(t, c, "PostToolUse", map[string]any{"session_id": "s1", "cwd": repo, "tool_name": "Write",
			"tool_input": map[string]any{"file_path": f}}); errs == "" {
			t.Fatal("no error reported")
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) != 2 || !spool.Pending(dir) {
		t.Fatalf("spool: %v", files)
	}
	var ev api.Event
	b, _ := os.ReadFile(files[0])
	if err := json.Unmarshal(b, &ev); err != nil || ev.Type != api.Touch || ev.Source != "spool" || ev.Paths[0] != "a.go" {
		t.Fatalf("%s %v", b, err)
	}
	// other events are not spooled
	run(t, c, "UserPromptSubmit", map[string]any{"session_id": "s1", "cwd": repo, "prompt": "x"})
	if files, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(files) != 2 {
		t.Fatalf("prompt spooled: %v", files)
	}
}
