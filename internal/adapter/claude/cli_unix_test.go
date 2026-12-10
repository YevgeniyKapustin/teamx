//go:build unix

package claude

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/enyonee/teamx/internal/adapter"
)

// With the claude CLI on PATH, the user-scope MCP server is registered through
// "claude mcp add/remove -s user" so a running Claude Code, which rewrites ~/.claude.json,
// does not race with the installer; teamx itself leaves the file alone.
func TestInstallUserScopeUsesClaudeCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	bin := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	claudeJSON := filepath.Join(dir, ".claude.json")
	orig := `{"mcpServers":{"other":{"command":"x"},"team":{"type":"stdio","command":"/old/teamx","args":["mcp","--agent","claude"]}}}`
	if err := os.WriteFile(claudeJSON, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	a := Adapter{}
	opts := adapter.InstallOptions{Scope: "user", Binary: "/opt/teamx"}
	if _, err := a.Install(opts); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Uninstall(opts); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(log)
	want := "mcp remove -s user team\nmcp add -s user team -- /opt/teamx mcp --agent claude\nmcp remove -s user team\n"
	if string(calls) != want {
		t.Fatalf("claude calls:\n%s\nwant:\n%s", calls, want)
	}
	if b, _ := os.ReadFile(claudeJSON); string(b) != orig {
		t.Fatalf("teamx wrote %s itself: %s", claudeJSON, b)
	}
	if countOurHooks(readJSON(t, filepath.Join(dir, "settings.json"))) != 0 {
		t.Fatal("hooks left after uninstall")
	}
	// already registered with this binary (as the CLI writes it): nothing to run
	_ = os.Remove(log)
	cur := `{"mcpServers":{"team":{"type":"stdio","command":"/opt/teamx","args":["mcp","--agent","claude"],"env":{}}}}`
	if err := os.WriteFile(claudeJSON, []byte(cur), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Install(opts); err != nil {
		t.Fatal(err)
	}
	if calls, _ := os.ReadFile(log); len(calls) != 0 {
		t.Fatalf("reinstall ran claude: %s", calls)
	}
}
