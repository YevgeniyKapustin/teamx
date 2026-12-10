package claude

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/enyonee/teamx/internal/adapter"
	"github.com/enyonee/teamx/internal/cmdline"
	"github.com/enyonee/teamx/internal/jsonfile"
)

// Scopes:
//
//	user     hooks -> <claude dir>/settings.json, MCP -> ~/.claude.json (mcpServers); the MCP
//	         entry goes through "claude mcp add/remove -s user" when the claude CLI is on
//	         PATH: a running Claude Code rewrites ~/.claude.json and would race a direct edit
//	project  hooks -> <project>/.claude/settings.local.json (+ enabledMcpjsonServers),
//	         MCP   -> <project>/.mcp.json
//
// Our entries are recognised by their command and replaced, never duplicated.
const (
	mcpName     = "team"
	hookMark    = " hook --agent claude "
	hookTimeout = 10 // seconds; the hook itself gives up on the network sooner
)

func claudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func claudeJSON() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude.json")
}

func targets(o adapter.InstallOptions) (settings, mcp string, err error) {
	switch o.Scope {
	case "user", "":
		return filepath.Join(claudeDir(), "settings.json"), claudeJSON(), nil
	case "project":
		d := o.ProjectDir
		if d == "" {
			d, _ = os.Getwd()
		}
		d, _ = filepath.Abs(d)
		return filepath.Join(d, ".claude", "settings.local.json"), filepath.Join(d, ".mcp.json"), nil
	}
	return "", "", fmt.Errorf("scope must be user or project, got %q", o.Scope)
}

// HookCommand is the command line written for a native event (see package cmdline for how
// the binary path is rendered on each system).
func HookCommand(binary, event string) (string, error) {
	exe, err := cmdline.Executable(binary)
	if err != nil {
		return "", err
	}
	return exe + hookMark + event, nil
}

// hookCommand is HookCommand for a binary path Install has already checked.
func hookCommand(binary, event string) string {
	c, _ := HookCommand(binary, event)
	return c
}

func isOurHook(h any) bool {
	m, ok := h.(map[string]any)
	if !ok {
		return false
	}
	cmd, _ := m["command"].(string)
	return strings.Contains(cmd, hookMark)
}

func stripHooks(settings map[string]any) {
	hooks, ok := settings["hooks"].(map[string]any)
	if !ok {
		return
	}
	for event, v := range hooks {
		groups, _ := v.([]any)
		var kept []any
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			inner, ok2 := gm["hooks"].([]any)
			if !ok || !ok2 {
				kept = append(kept, g)
				continue
			}
			var keep []any
			for _, h := range inner {
				if !isOurHook(h) {
					keep = append(keep, h)
				}
			}
			if len(keep) > 0 {
				ng := map[string]any{}
				for k, val := range gm {
					ng[k] = val
				}
				ng["hooks"] = keep
				kept = append(kept, ng)
			} else if len(inner) == 0 {
				kept = append(kept, g)
			}
		}
		if len(kept) > 0 {
			hooks[event] = kept
		} else {
			delete(hooks, event)
		}
	}
	if len(hooks) == 0 {
		delete(settings, "hooks")
	}
}

func isOurMCP(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	cmd, _ := m["command"].(string)
	args, _ := m["args"].([]any)
	return strings.Contains(filepath.Base(cmd), "teamx") && len(args) > 0 && args[0] == "mcp"
}

// Install implements adapter.Adapter.
func (Adapter) Install(o adapter.InstallOptions) ([]string, error) {
	if !filepath.IsAbs(o.Binary) {
		return nil, fmt.Errorf("binary path must be absolute: %q", o.Binary)
	}
	if _, err := cmdline.Executable(o.Binary); err != nil {
		return nil, err
	}
	settingsPath, mcpPath, err := targets(o)
	if err != nil {
		return nil, err
	}
	var changes []string

	mcp, err := jsonfile.Load(mcpPath)
	if err != nil {
		return nil, err
	}
	servers, _ := mcp.Data["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	if existing, ok := servers[mcpName]; ok && !isOurMCP(existing) {
		return nil, fmt.Errorf("%s: an unrelated MCP server named %q exists; not overwriting it", mcpPath, mcpName)
	}

	settings, err := jsonfile.Load(settingsPath)
	if err != nil {
		return nil, err
	}
	stripHooks(settings.Data)
	hooks, _ := settings.Data["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, ev := range events {
		groups, _ := hooks[ev].([]any)
		group := map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": hookCommand(o.Binary, ev), "timeout": hookTimeout}}}
		if m := matchers[ev]; m != "" {
			group["matcher"] = m
		}
		hooks[ev] = append(groups, group)
	}
	settings.Data["hooks"] = hooks
	if o.Scope == "project" {
		enabled, _ := settings.Data["enabledMcpjsonServers"].([]any)
		found := false
		for _, e := range enabled {
			if e == mcpName {
				found = true
			}
		}
		if !found {
			settings.Data["enabledMcpjsonServers"] = append(enabled, mcpName)
		}
	}
	if err := settings.Save(o.DryRun, &changes); err != nil {
		return changes, err
	}

	entry := map[string]any{"type": "stdio", "command": o.Binary, "args": []any{"mcp", "--agent", "claude"}}
	if cli := claudeCLI(o); cli != "" {
		existing, had := servers[mcpName]
		if em, ok := existing.(map[string]any); had && ok && em["command"] == o.Binary && reflect.DeepEqual(em["args"], entry["args"]) {
			return changes, nil
		}
		if had {
			if err := runClaude(cli, o.DryRun, &changes, "mcp", "remove", "-s", "user", mcpName); err != nil {
				return changes, err
			}
		}
		err := runClaude(cli, o.DryRun, &changes, "mcp", "add", "-s", "user", mcpName, "--", o.Binary, "mcp", "--agent", "claude")
		return changes, err
	}
	servers[mcpName] = entry
	mcp.Data["mcpServers"] = servers
	if err := mcp.Save(o.DryRun, &changes); err != nil {
		return changes, err
	}
	return changes, nil
}

// claudeCLI is the claude binary that manages ~/.claude.json for the user scope, "" when it
// is not on PATH (the installer then edits the file itself; Claude Code should be closed).
func claudeCLI(o adapter.InstallOptions) string {
	if o.Scope == "project" {
		return ""
	}
	p, err := exec.LookPath("claude")
	if err != nil {
		return ""
	}
	return p
}

func runClaude(cli string, dryRun bool, changes *[]string, args ...string) error {
	line := "claude " + strings.Join(args, " ")
	if dryRun {
		*changes = append(*changes, "would run "+line)
		return nil
	}
	if out, err := exec.Command(cli, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", line, err, strings.TrimSpace(string(out)))
	}
	*changes = append(*changes, "ran "+line)
	return nil
}

// Uninstall implements adapter.Adapter.
func (Adapter) Uninstall(o adapter.InstallOptions) ([]string, error) {
	settingsPath, mcpPath, err := targets(o)
	if err != nil {
		return nil, err
	}
	var changes []string
	settings, err := jsonfile.Load(settingsPath)
	if err != nil {
		return nil, err
	}
	if settings.Exists() {
		stripHooks(settings.Data)
		if enabled, ok := settings.Data["enabledMcpjsonServers"].([]any); ok {
			var keep []any
			for _, e := range enabled {
				if e != mcpName {
					keep = append(keep, e)
				}
			}
			if len(keep) == 0 {
				delete(settings.Data, "enabledMcpjsonServers")
			} else {
				settings.Data["enabledMcpjsonServers"] = keep
			}
		}
		if err := settings.Save(o.DryRun, &changes); err != nil {
			return changes, err
		}
	}
	mcp, err := jsonfile.Load(mcpPath)
	if err != nil {
		return changes, err
	}
	if servers, ok := mcp.Data["mcpServers"].(map[string]any); ok && mcp.Exists() && isOurMCP(servers[mcpName]) {
		if cli := claudeCLI(o); cli != "" {
			return changes, runClaude(cli, o.DryRun, &changes, "mcp", "remove", "-s", "user", mcpName)
		}
		delete(servers, mcpName)
		if err := mcp.Save(o.DryRun, &changes); err != nil {
			return changes, err
		}
	}
	return changes, nil
}
