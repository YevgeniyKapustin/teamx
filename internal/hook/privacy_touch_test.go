package hook_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// recorder is a server that records the events it receives.
func recorder(t *testing.T) (*client.Client, func() []api.Event) {
	t.Helper()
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
	t.Cleanup(srv.Close)
	return &client.Client{URL: srv.URL, HTTP: srv.Client()}, func() []api.Event {
		mu.Lock()
		defer mu.Unlock()
		return append([]api.Event(nil), got...)
	}
}

func privatePaths(t *testing.T, paths ...string) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "config.json")
	b, _ := json.Marshal(client.Config{PrivatePaths: paths})
	if err := os.WriteFile(cfg, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEAMX_CONFIG", cfg)
}

func touchEnv(t *testing.T) {
	t.Helper()
	t.Setenv("TEAMX_SPOOL", t.TempDir())
	t.Setenv("TEAMX_REPO", "")
	t.Setenv("TEAMX_TASK", "")
	t.Setenv("TEAMX", "")
	as(t, "Alice", "alice@example.com")
}

// A private session (its directory is in private_paths) that edits a file of another,
// public repository sends nothing: privacy is decided by the session, not by the file.
func TestPrivateSessionEditingPublicRepoSendsNothing(t *testing.T) {
	c, got := recorder(t)
	touchEnv(t)
	priv, pub := gitRepo(t), gitRepo(t)
	privatePaths(t, priv)
	run(t, c, "PostToolUse", map[string]any{"session_id": "s1", "cwd": priv, "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": filepath.Join(pub, "x.go")}})
	runAgent(t, c, "codex", "PostToolUse", map[string]any{"session_id": "s1", "cwd": priv, "tool_name": "apply_patch",
		"tool_input": map[string]any{"command": "*** Begin Patch\n*** Update File: " + filepath.Join(pub, "y.go") + "\n*** End Patch"}})
	if evs := got(); len(evs) != 0 {
		t.Fatalf("private session sent: %+v", evs)
	}
	if spool.Pending(spool.Dir()) {
		t.Fatal("private session spooled a touch")
	}
}

// A public session's patch over a public and a private repository reports only the public one.
func TestTouchOfPrivateRepoDropped(t *testing.T) {
	c, got := recorder(t)
	touchEnv(t)
	pub, secret := gitRepo(t), gitRepo(t)
	privatePaths(t, secret)
	patch := "*** Begin Patch\n*** Update File: " + filepath.Join(pub, "a.go") + "\n*** Update File: " +
		filepath.Join(secret, "b.go") + "\n*** Add File: " + filepath.Join(pub, "c.go") + "\n*** End Patch"
	runAgent(t, c, "codex", "PostToolUse", map[string]any{"session_id": "s1", "cwd": pub, "tool_name": "apply_patch",
		"tool_input": map[string]any{"command": patch}})
	evs := got()
	if len(evs) != 1 || evs[0].Repo != filepath.Base(pub) || strings.Join(evs[0].Paths, ",") != "a.go,c.go" {
		t.Fatalf("events: %+v", evs)
	}
	// the private repository first in the patch: still only the public one
	patch = "*** Begin Patch\n*** Update File: " + filepath.Join(secret, "b.go") + "\n*** Update File: " +
		filepath.Join(pub, "a.go") + "\n*** End Patch"
	runAgent(t, c, "codex", "PostToolUse", map[string]any{"session_id": "s1", "cwd": pub, "tool_name": "apply_patch",
		"tool_input": map[string]any{"command": patch}})
	if evs = got(); len(evs) != 2 || evs[1].Repo != filepath.Base(pub) {
		t.Fatalf("events: %+v", evs)
	}
}

// Secrets in touched paths are scrubbed before they leave the machine.
func TestTouchPathsRedacted(t *testing.T) {
	c, got := recorder(t)
	touchEnv(t)
	repo := gitRepo(t)
	key := "sk-ant-" + strings.Repeat("a1B2", 6)
	run(t, c, "PostToolUse", map[string]any{"session_id": "s1", "cwd": repo, "tool_name": "Write",
		"tool_input": map[string]any{"file_path": filepath.Join(repo, "keys", key+".txt")}})
	evs := got()
	if len(evs) != 1 || strings.Contains(evs[0].Paths[0], key) || !strings.Contains(evs[0].Paths[0], "REDACTED") {
		t.Fatalf("events: %+v", evs)
	}
}

// Hermes' post_tool_call cannot show an answer: the overlap it creates reaches the Hermes
// session on its next pre_llm_call instead of being spent on the lost answer.
func TestHermesHearsOverlapOnNextPrompt(t *testing.T) {
	pool := testpg.Pool(t)
	srv := httptest.NewServer(server.Handler(core.New(pool, core.Config{}), pool.Ping, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()
	c := &client.Client{URL: srv.URL, HTTP: srv.Client()}
	touchEnv(t)
	t.Setenv("TEAMX_REPO", "github.com/acme/overlap")
	t.Setenv("HERMES_HOME", t.TempDir()) // no state.db
	repo := gitRepo(t)
	run(t, c, "SessionStart", map[string]any{"session_id": "a1", "cwd": repo, "source": "startup"})
	run(t, c, "PostToolUse", map[string]any{"session_id": "a1", "cwd": repo, "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": filepath.Join(repo, "x.go")}})

	as(t, "Hank", "hank@example.com")
	in := func(event string, extra map[string]any) map[string]any {
		m := hermesIn(event, "h1", extra)
		m["cwd"] = repo
		return m
	}
	runAgent(t, c, "hermes", "pre_llm_call", in("pre_llm_call", map[string]any{"user_message": "edit x",
		"is_first_turn": true, "conversation_history": []any{}}))
	tool := in("post_tool_call", map[string]any{"status": "ok"})
	tool["tool_name"], tool["tool_input"] = "write_file", map[string]any{"path": "x.go", "content": "y"}
	if out, _ := runAgent(t, c, "hermes", "post_tool_call", tool); out != "" {
		t.Fatalf("observer hook printed %q", out)
	}
	out, _ := runAgent(t, c, "hermes", "pre_llm_call", in("pre_llm_call", map[string]any{"user_message": "go on",
		"is_first_turn": false, "conversation_history": []any{}}))
	if ctx := hermesContext(t, out); !strings.Contains(ctx, "Overlaps with teammates' live sessions") ||
		!strings.Contains(ctx, "Alice") || !strings.Contains(ctx, "x.go") {
		t.Fatalf("next prompt lacks the overlap:\n%s", ctx)
	}
}

// A public session editing a file under a private subdirectory of its own repository
// (private_paths names the subdirectory) does not report that file: privacy is checked for
// each file's directory, not only for the repository root.
func TestTouchInPrivateSubdirDropped(t *testing.T) {
	c, got := recorder(t)
	touchEnv(t)
	pub := gitRepo(t)
	if err := os.MkdirAll(filepath.Join(pub, "secret", "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	privatePaths(t, filepath.Join(pub, "secret"))
	run(t, c, "PostToolUse", map[string]any{"session_id": "s1", "cwd": pub, "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": filepath.Join(pub, "secret", "b.go")}})
	run(t, c, "PostToolUse", map[string]any{"session_id": "s1", "cwd": pub, "tool_name": "Write",
		"tool_input": map[string]any{"file_path": "secret/deep/c.go"}})
	if evs := got(); len(evs) != 0 {
		t.Fatalf("private file sent: %+v", evs)
	}
	patch := "*** Begin Patch\n*** Update File: " + filepath.Join(pub, "a.go") + "\n*** Update File: " +
		filepath.Join(pub, "secret", "b.go") + "\n*** End Patch"
	runAgent(t, c, "codex", "PostToolUse", map[string]any{"session_id": "s1", "cwd": pub, "tool_name": "apply_patch",
		"tool_input": map[string]any{"command": patch}})
	evs := got()
	if len(evs) != 1 || strings.Join(evs[0].Paths, ",") != "a.go" {
		t.Fatalf("events: %+v", evs)
	}
	if spool.Pending(spool.Dir()) {
		t.Fatal("private file spooled")
	}
}
