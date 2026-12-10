package hermes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/enyonee/teamx/internal/adapter"
	"github.com/enyonee/teamx/internal/api"
)

func toolPl(sid, tool string, input map[string]any, status string) []byte {
	b, _ := json.Marshal(map[string]any{"hook_event_name": "post_tool_call", "tool_name": tool, "tool_input": input,
		"session_id": sid, "cwd": "/proc-cwd", "profile": "default", "extra": map[string]any{"status": status, "result": "{}"}})
	return b
}

func TestParsePostToolCall(t *testing.T) {
	newState(t)
	a := Adapter{}
	ev, err := a.Parse("post_tool_call", toolPl("s1", "write_file", map[string]any{"path": "src/a.py", "content": "x"}, "ok"))
	if err != nil || ev == nil || ev.Type != api.Touch || ev.SessionID != "s1" || ev.Cwd != "/project" || !reflect.DeepEqual(ev.Paths, []string{"src/a.py"}) {
		t.Fatalf("write_file: %+v %v", ev, err)
	}
	v4a := "*** Begin Patch\n*** Update File: a.py\n@@\n-x\n+y\n*** Add File: /abs/b.py\n+z\n*** End Patch"
	ev, _ = a.Parse("post_tool_call", toolPl("s1", "patch", map[string]any{"mode": "patch", "patch": v4a}, "ok"))
	if ev == nil || !reflect.DeepEqual(ev.Paths, []string{"a.py", "/abs/b.py"}) {
		t.Fatalf("v4a: %+v", ev)
	}
	ev, _ = a.Parse("post_tool_call", toolPl("s1", "patch", map[string]any{"path": "c.py", "old_string": "a", "new_string": "b"}, "ok"))
	if ev == nil || !reflect.DeepEqual(ev.Paths, []string{"c.py"}) {
		t.Fatalf("replace: %+v", ev)
	}
	// a delegated child's edit counts for the parent session
	ev, _ = a.Parse("post_tool_call", toolPl("c1", "write_file", map[string]any{"path": "d.py"}, "ok"))
	if ev == nil || ev.SessionID != "s1" {
		t.Fatalf("child: %+v", ev)
	}
	for _, in := range [][]byte{
		toolPl("s1", "write_file", map[string]any{"path": "e.py"}, "error"),
		toolPl("s1", "terminal", map[string]any{"command": "ls"}, "ok"),
		toolPl("s1", "write_file", map[string]any{}, "ok"),
	} {
		if ev, err := a.Parse("post_tool_call", in); ev != nil || err != nil {
			t.Fatalf("%s: %+v %v", in, ev, err)
		}
	}
	if out := a.Render("post_tool_call", api.EventResponse{Context: "x"}); out != nil {
		t.Fatalf("observer hook rendered %s", out)
	}
}

func TestInstallPostToolCallMatcher(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	bin := filepath.Join(t.TempDir(), "teamx")
	_ = os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	if _, err := (Adapter{}).Install(adapter.InstallOptions{Binary: bin}); err != nil {
		t.Fatal(err)
	}
	c, _ := readCfg(t, filepath.Join(home, "config.yaml"))
	h := c.Hooks["post_tool_call"]
	if len(h) != 1 || h[0]["matcher"] != EditTools || h[0]["command"] != bin+" hook --agent hermes post_tool_call" {
		t.Fatalf("%+v", h)
	}
	found := false
	for _, e := range readAllow(t, filepath.Join(home, allowFile)) {
		found = found || e["event"] == "post_tool_call"
	}
	if !found {
		t.Fatal("post_tool_call not approved")
	}
}
