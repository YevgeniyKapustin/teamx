package hermes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/enyonee/teamx/internal/adapter"
)

const foreignYAML = `# Hermes settings
model:
  default: some/model   # keep this comment
hooks_auto_accept: false
hooks:
  pre_tool_call:
    - command: /usr/local/bin/guard.sh
      matcher: terminal
      timeout: 5
  pre_llm_call:
    - command: other-context
mcp_servers:
  plane:
    command: npx
    args: [plane-mcp]
`

type cfgDoc struct {
	Model           map[string]any              `yaml:"model"`
	HooksAutoAccept bool                        `yaml:"hooks_auto_accept"`
	Hooks           map[string][]map[string]any `yaml:"hooks"`
	MCPServers      map[string]map[string]any   `yaml:"mcp_servers"`
}

func readCfg(t *testing.T, p string) (cfgDoc, string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var c cfgDoc
	if err := yaml.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c, string(b)
}

func readAllow(t *testing.T, p string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Approvals []map[string]any `json:"approvals"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v.Approvals
}

func TestInstallUninstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	cfgPath, allowPath := filepath.Join(home, "config.yaml"), filepath.Join(home, allowFile)
	_ = os.WriteFile(cfgPath, []byte(foreignYAML), 0o644)
	_ = os.WriteFile(allowPath, []byte(`{"approvals":[{"event":"pre_tool_call","command":"/usr/local/bin/guard.sh","approved_at":"2026-01-01T00:00:00Z","script_mtime_at_approval":null}]}`), 0o600)
	bin := filepath.Join(t.TempDir(), "teamx")
	_ = os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	a := Adapter{}
	o := adapter.InstallOptions{Binary: bin}
	if _, err := a.Install(adapter.InstallOptions{Binary: bin, Scope: "project"}); err == nil {
		t.Fatal("project scope accepted")
	}
	if _, err := a.Install(o); err != nil {
		t.Fatal(err)
	}
	c, text := readCfg(t, cfgPath)
	if !strings.Contains(text, "# keep this comment") || !strings.Contains(text, "# Hermes settings") ||
		c.Model["default"] != "some/model" || c.HooksAutoAccept {
		t.Fatalf("foreign config lost:\n%s", text)
	}
	if len(c.Hooks["pre_tool_call"]) != 1 || c.Hooks["pre_tool_call"][0]["matcher"] != "terminal" {
		t.Fatalf("pre_tool_call: %+v", c.Hooks["pre_tool_call"])
	}
	pre := c.Hooks["pre_llm_call"]
	if len(pre) != 2 || pre[0]["command"] != "other-context" || pre[1]["command"] != hookCommand(bin, "pre_llm_call") || pre[1]["timeout"] != 10 {
		t.Fatalf("pre_llm_call: %+v", pre)
	}
	for _, e := range hookEvents {
		if n := len(c.Hooks[e.Name]); n == 0 {
			t.Fatalf("%s not wired", e.Name)
		}
	}
	if c.MCPServers["plane"]["command"] != "npx" || c.MCPServers["team"]["command"] != bin {
		t.Fatalf("mcp: %+v", c.MCPServers)
	}
	ap := readAllow(t, allowPath)
	if len(ap) != 1+len(hookEvents) || ap[0]["command"] != "/usr/local/bin/guard.sh" {
		t.Fatalf("allowlist: %+v", ap)
	}
	for _, e := range ap[1:] {
		if !strings.HasPrefix(e["command"].(string), hookCommand(bin, "")) || e["script_mtime_at_approval"] == nil ||
			!strings.HasSuffix(e["approved_at"].(string), "Z") || !strings.HasSuffix(e["command"].(string), e["event"].(string)) {
			t.Fatalf("approval: %+v", e)
		}
	}

	// idempotent
	// a fresh config written by install alone stays byte-identical on reinstall too
	before, _ := os.ReadFile(cfgPath)
	beforeAllow, _ := os.ReadFile(allowPath)
	if ch, err := a.Install(o); err != nil || strings.Contains(strings.Join(ch, "\n"), "updated") {
		t.Fatalf("reinstall: %v %v", ch, err)
	}
	after, _ := os.ReadFile(cfgPath)
	afterAllow, _ := os.ReadFile(allowPath)
	if string(before) != string(after) || string(beforeAllow) != string(afterAllow) {
		t.Fatal("reinstall changed files")
	}

	// the binary was rebuilt: approvals are renewed with its new mtime
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(bin, later, later)
	if _, err := a.Install(o); err != nil {
		t.Fatal(err)
	}
	for _, e := range readAllow(t, allowPath)[1:] {
		if e["script_mtime_at_approval"] != isoUTC(later) {
			t.Fatalf("approval not renewed: %+v", e)
		}
	}

	// the binary moved: commands and approvals follow, no duplicates
	bin2 := absBin("/opt/teamx")
	if _, err := a.Install(adapter.InstallOptions{Binary: bin2}); err != nil {
		t.Fatal(err)
	}
	c, _ = readCfg(t, cfgPath)
	if len(c.Hooks["pre_llm_call"]) != 2 || c.Hooks["pre_llm_call"][1]["command"] != hookCommand(bin2, "pre_llm_call") {
		t.Fatalf("moved binary: %+v", c.Hooks["pre_llm_call"])
	}
	if ap := readAllow(t, allowPath); len(ap) != 1+len(hookEvents) {
		t.Fatalf("allowlist after move: %+v", ap)
	}

	if _, err := a.Uninstall(adapter.InstallOptions{Binary: bin2}); err != nil {
		t.Fatal(err)
	}
	c, text = readCfg(t, cfgPath)
	if strings.Contains(text, "teamx") || c.MCPServers["team"] != nil || len(c.Hooks) != 2 ||
		!strings.Contains(text, "# keep this comment") || c.MCPServers["plane"] == nil {
		t.Fatalf("after uninstall:\n%s", text)
	}
	if ap := readAllow(t, allowPath); len(ap) != 1 {
		t.Fatalf("allowlist after uninstall: %+v", ap)
	}
	if ch, err := a.Uninstall(o); err != nil || len(ch) != 0 {
		t.Fatalf("second uninstall: %v %v", ch, err)
	}
}

// Vectors from Python: datetime.fromtimestamp(sec + nsec*1e-9, UTC).isoformat().
func TestIsoUTC(t *testing.T) {
	for ns, want := range map[int64]string{
		1796906424717314720: "2026-12-10T12:40:24.717315Z",
		1796906424717315500: "2026-12-10T12:40:24.717315Z",
		1796906424999999700: "2026-12-10T12:40:25Z",
		1796906424000000499: "2026-12-10T12:40:24Z",
	} {
		if got := isoUTC(time.Unix(0, ns)); got != want {
			t.Fatalf("%d: %s, want %s", ns, got, want)
		}
	}
}

func TestInstallFreshAndConflicts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	a := Adapter{}
	o := adapter.InstallOptions{Binary: absBin("/b/teamx")}
	if ch, err := a.Install(adapter.InstallOptions{Binary: absBin("/b/teamx"), DryRun: true}); err != nil || len(ch) < 2 {
		t.Fatalf("dry run: %v %v", ch, err)
	}
	if _, err := os.Stat(filepath.Join(home, "config.yaml")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote files")
	}
	if _, err := a.Install(o); err != nil {
		t.Fatal(err)
	}
	if ch, err := a.Install(o); err != nil || strings.Contains(strings.Join(ch, "\n"), "updated") {
		t.Fatalf("reinstall of a fresh config: %v %v", ch, err)
	}
	if _, err := a.Uninstall(o); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, "config.yaml"))
	if strings.TrimSpace(string(b)) != "{}" {
		t.Fatalf("config left: %q", b)
	}
	_ = os.WriteFile(filepath.Join(home, "config.yaml"), []byte("mcp_servers:\n  team:\n    url: http://x\n"), 0o600)
	if _, err := a.Install(o); err == nil || !strings.Contains(err.Error(), "unrelated") {
		t.Fatalf("conflict: %v", err)
	}
	_ = os.WriteFile(filepath.Join(home, "config.yaml"), []byte("- a list\n"), 0o600)
	if _, err := a.Install(o); err == nil {
		t.Fatal("non-mapping config accepted")
	}
}

// A config linked from a dotfiles repository stays a link through install and uninstall.
func TestInstallKeepsSymlinkedConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	real := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(real, []byte(foreignYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "config.yaml")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create a symbolic link here (Windows needs developer mode or admin): %v", err)
	}
	o := adapter.InstallOptions{Binary: absBin("/b/teamx")}
	for i, step := range []func(adapter.InstallOptions) ([]string, error){Adapter{}.Install, Adapter{}.Uninstall} {
		if _, err := step(o); err != nil {
			t.Fatal(err)
		}
		if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("step %d replaced the link with a regular file", i)
		}
		b, _ := os.ReadFile(real)
		if has := strings.Contains(string(b), "teamx"); has != (i == 0) {
			t.Fatalf("step %d: real file has teamx=%v:\n%s", i, has, b)
		}
	}
}

// The allowlist install created is removed again once nothing but our approvals was in it;
// one that existed before is kept, even when it ends up empty.
func TestUninstallRemovesCreatedAllowlist(t *testing.T) {
	o := adapter.InstallOptions{Binary: absBin("/b/teamx")}
	for _, pre := range []string{"", `{"approvals": []}`} {
		home := t.TempDir()
		t.Setenv("HERMES_HOME", home)
		allow := filepath.Join(home, allowFile)
		if pre != "" {
			if err := os.WriteFile(allow, []byte(pre), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, step := range []func(adapter.InstallOptions) ([]string, error){Adapter{}.Install, Adapter{}.Install, Adapter{}.Uninstall} {
			if _, err := step(o); err != nil {
				t.Fatal(err)
			}
		}
		_, err := os.Stat(allow)
		if existed := err == nil; existed != (pre != "") {
			t.Errorf("pre-existing %v: allowlist exists after uninstall: %v", pre != "", existed)
		}
		if left, _ := filepath.Glob(filepath.Join(home, "*teamx-created*")); len(left) != 0 {
			t.Errorf("markers left: %v", left)
		}
	}
}

// absBin makes a Unix-style test path absolute on Windows too (C:\opt\teamx).
func absBin(p string) string {
	if runtime.GOOS == "windows" {
		return "C:" + filepath.FromSlash(p)
	}
	return p
}
