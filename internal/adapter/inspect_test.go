package adapter_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/enyonee/teamx/internal/adapter"
	_ "github.com/enyonee/teamx/internal/adapter/claude"
	_ "github.com/enyonee/teamx/internal/adapter/codex"
	_ "github.com/enyonee/teamx/internal/adapter/hermes"
)

// Each adapter reports its own installation (teamx doctor asks it): every native event wired
// and the MCP server configured after Install, nothing after Uninstall.
func TestInspectFollowsInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("HERMES_HOME", filepath.Join(home, ".hermes"))
	t.Setenv("PATH", t.TempDir()) // no agent CLIs: install edits the files directly
	bin := filepath.Join(home, "bin", "teamx")
	_ = os.MkdirAll(filepath.Dir(bin), 0o755)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	for _, name := range []string{"claude", "codex", "hermes"} {
		a, err := adapter.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if in := a.Inspect(project); len(in.Hooks) != 0 || in.MCP != "" {
			t.Fatalf("%s before install: %+v", name, in)
		}
		if _, err := a.Install(adapter.InstallOptions{Binary: bin}); err != nil {
			t.Fatalf("%s install: %v", name, err)
		}
		in := a.Inspect(project)
		if !in.Used || in.MCP == "" || !slices.Contains(a.NativeEvents(), in.EditEvent) {
			t.Fatalf("%s after install: %+v", name, in)
		}
		for _, e := range a.NativeEvents() {
			if len(in.Hooks[e]) != 1 {
				t.Fatalf("%s: event %s wired %d times: %+v", name, e, len(in.Hooks[e]), in.Hooks)
			}
		}
		if _, err := a.Uninstall(adapter.InstallOptions{}); err != nil {
			t.Fatalf("%s uninstall: %v", name, err)
		}
		if in := a.Inspect(project); len(in.Hooks) != 0 || in.MCP != "" {
			t.Fatalf("%s after uninstall: %+v", name, in)
		}
	}
}
