package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/enyonee/teamx/internal/adapter"
	"github.com/enyonee/teamx/internal/client"
	"github.com/enyonee/teamx/internal/hook"
	"github.com/enyonee/teamx/internal/ident"
	"github.com/enyonee/teamx/internal/privacy"
	"github.com/enyonee/teamx/internal/spool"
)

// check is one line of the doctor report.
type check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | fail
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

func ok(name, detail string) check { return check{Name: name, Status: "ok", Detail: detail} }
func warn(name, detail, fix string) check {
	return check{Name: name, Status: "warn", Detail: detail, Fix: fix}
}
func fail(name, detail, fix string) check {
	return check{Name: name, Status: "fail", Detail: detail, Fix: fix}
}

// doctorCmd runs every check, prints the report and returns the exit code: 1 when anything
// failed, 0 otherwise (warnings do not fail).
func doctorCmd(args []string, stdout, stderr io.Writer, cwd string) int {
	fs := newFlags("doctor", stderr)
	asJSON := fs.Bool("json", false, "machine-readable output")
	timeout := fs.Duration("timeout", 5*time.Second, "server timeout")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	checks := runDoctor(cwd, *timeout)
	failed := 0
	for _, c := range checks {
		if c.Status == "fail" {
			failed++
		}
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{"ok": failed == 0, "checks": checks})
	} else {
		fmt.Fprint(stdout, renderDoctor(checks))
	}
	if failed > 0 {
		return 1
	}
	return 0
}

func renderDoctor(checks []check) string {
	var b strings.Builder
	b.WriteString("teamx doctor\n")
	counts := map[string]int{}
	width := 0
	for _, c := range checks {
		width = max(width, len(c.Name))
	}
	for _, c := range checks {
		counts[c.Status]++
		fmt.Fprintf(&b, "  %-4s  %-*s  %s\n", c.Status, width, c.Name, c.Detail)
		if c.Fix != "" {
			fmt.Fprintf(&b, "        %-*s  fix: %s\n", width, "", c.Fix)
		}
	}
	fmt.Fprintf(&b, "\n%d ok, %d warn, %d fail", counts["ok"], counts["warn"], counts["fail"])
	switch {
	case counts["fail"] > 0:
		b.WriteString(": fix the failed items first\n")
	case counts["warn"] > 0:
		b.WriteString(": works, but see the warnings\n")
	default:
		b.WriteString(": all good\n")
	}
	return b.String()
}

func runDoctor(cwd string, timeout time.Duration) []check {
	checks := []check{checkServer(timeout)}
	checks = append(checks, checkIdentity(cwd), checkRepo(cwd), checkPrivate(cwd))
	if hook.Disabled() {
		checks = append(checks, warn("switch", "TEAMX=off is set: every hook does nothing", "unset TEAMX to turn teamx back on"))
	}
	for _, a := range []string{"claude", "codex", "hermes"} {
		checks = append(checks, checkAgent(a, cwd)...)
	}
	checks = append(checks, checkSpool(), checkBreaker())
	return checks
}

// ---------------------------------------------------------------- server

func checkServer(timeout time.Duration) check {
	target := client.LoadConfig().URL
	source := urlSource()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := &client.Client{URL: target, HTTP: &http.Client{}}
	var out struct {
		Version string `json:"version"`
	}
	t0 := time.Now()
	err := c.Do(ctx, "GET", "/health", nil, &out)
	ms := time.Since(t0).Milliseconds()
	if err != nil {
		what, hint := diagnose(err, target, timeout)
		fix := hint
		if fix == "" {
			fix = "check the URL (set it with `teamx install --url URL` or TEAMX_URL)"
		}
		return fail("server", fmt.Sprintf("%s (URL from %s): %s", target, source, what), fix)
	}
	detail := fmt.Sprintf("%s (URL from %s): answers, database ok, server %s, %d ms", target, source,
		orUnknown(out.Version), ms)
	if ms > 1500 {
		return warn("server", detail, "slow answer: a VPN or a distant host adds delay to every hook; hooks give up after a few seconds")
	}
	if out.Version != "" && version != "dev" && out.Version != "dev" && out.Version != version {
		return warn("server", detail+fmt.Sprintf("; this teamx is %s", version),
			"client and server versions differ: update the older one")
	}
	return ok("server", detail)
}

func orUnknown(v string) string {
	if v == "" {
		return "version unknown (older than v0.1.1)"
	}
	return v
}

// ---------------------------------------------------------------- identity, repository

func checkIdentity(cwd string) check {
	a := ident.Actor(cwd, "")
	src := func(envName, gitKey string) string {
		if os.Getenv(envName) != "" {
			return envName
		}
		return "git " + gitKey
	}
	detail := fmt.Sprintf("name %q (%s), e-mail %q (%s), host %q, key %s", a.Name, src("TEAMX_USER_NAME", "user.name"),
		a.Email, src("TEAMX_USER_EMAIL", "user.email"), a.Host, a.Key())
	switch {
	case a.Key() == "":
		return fail("identity", "no name and no e-mail: teammates cannot tell who you are",
			"git config --global user.name \"Your Name\" && git config --global user.email you@example.com")
	case a.Email == "":
		return warn("identity", detail, "no e-mail: your key is name@host and differs per machine; set `git config --global user.email`")
	}
	return ok("identity", detail)
}

func checkRepo(cwd string) check {
	repo, task := ident.Repo(cwd), ident.Task(cwd)
	if !strings.Contains(repo, "/") {
		return warn("repository", fmt.Sprintf("%s: no git remote origin, so the repository is the directory name %q; "+
			"clones in differently named directories will not match", cwd, repo),
			"run in a git checkout with an origin remote (`git remote add origin URL`) or set TEAMX_REPO")
	}
	if task == "" {
		task = "none (the branch name carries no task id)"
	}
	return ok("repository", fmt.Sprintf("%s, task %s", repo, task))
}

// ---------------------------------------------------------------- agents

func home() string { h, _ := os.UserHomeDir(); return h }

type agentFiles struct {
	dir       string   // the agent's home: absent means the agent is not used here
	hookFiles []string // JSON files with a "hooks" object (claude, codex)
	yamlFile  string   // hermes config.yaml
	mcpJSON   []string // JSON files with mcpServers.team (claude)
	mcpTOML   string   // codex config.toml
	mark      string
}

func agentLayout(agent, cwd string) agentFiles {
	switch agent {
	case "claude":
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		cj := filepath.Join(home(), ".claude.json")
		if dir != "" {
			cj = filepath.Join(dir, ".claude.json")
		} else {
			dir = filepath.Join(home(), ".claude")
		}
		return agentFiles{dir: dir, mark: " hook --agent claude ",
			hookFiles: []string{filepath.Join(dir, "settings.json"), filepath.Join(cwd, ".claude", "settings.local.json")},
			mcpJSON:   []string{cj, filepath.Join(cwd, ".mcp.json")}}
	case "codex":
		dir := os.Getenv("CODEX_HOME")
		if dir == "" {
			dir = filepath.Join(home(), ".codex")
		}
		return agentFiles{dir: dir, mark: " hook --agent codex ",
			hookFiles: []string{filepath.Join(dir, "hooks.json")}, mcpTOML: filepath.Join(dir, "config.toml")}
	}
	dir := os.Getenv("HERMES_HOME")
	if dir == "" {
		dir = filepath.Join(home(), ".hermes")
	}
	return agentFiles{dir: dir, mark: " hook --agent hermes ", yamlFile: filepath.Join(dir, "config.yaml")}
}

// commandsByEvent collects the hook commands of one agent configuration, per native event.
func hookCommands(f agentFiles) (map[string][]string, []string) {
	byEvent := map[string][]string{}
	var seen []string
	add := func(event, cmd string) {
		if strings.Contains(cmd, f.mark) {
			byEvent[event] = append(byEvent[event], cmd)
		}
	}
	for _, p := range f.hookFiles {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"hooks"`
		}
		if json.Unmarshal(b, &doc) != nil {
			continue
		}
		seen = append(seen, p)
		for event, groups := range doc.Hooks {
			for _, g := range groups {
				for _, h := range g.Hooks {
					add(event, h.Command)
				}
			}
		}
	}
	if f.yamlFile != "" {
		if b, err := os.ReadFile(f.yamlFile); err == nil {
			var doc struct {
				Hooks map[string][]struct {
					Command string `yaml:"command"`
				} `yaml:"hooks"`
			}
			if yaml.Unmarshal(b, &doc) == nil {
				seen = append(seen, f.yamlFile)
				for event, hs := range doc.Hooks {
					for _, h := range hs {
						add(event, h.Command)
					}
				}
			}
		}
	}
	return byEvent, seen
}

// mcpConfigured reports where the teamx MCP server is configured for the agent.
func mcpConfigured(agent string, f agentFiles) string {
	for _, p := range f.mcpJSON {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc map[string]json.RawMessage
		if json.Unmarshal(b, &doc) != nil {
			continue
		}
		var top struct {
			Servers map[string]json.RawMessage `json:"mcpServers"`
		}
		_ = json.Unmarshal(b, &top)
		if _, ok := top.Servers["team"]; ok {
			return p
		}
		// a user-level ~/.claude.json also keeps per-project servers
		var proj struct {
			Projects map[string]struct {
				Servers map[string]json.RawMessage `json:"mcpServers"`
			} `json:"projects"`
		}
		if json.Unmarshal(b, &proj) == nil {
			for _, pr := range proj.Projects {
				if _, ok := pr.Servers["team"]; ok {
					return p
				}
			}
		}
	}
	if f.mcpTOML != "" {
		if b, err := os.ReadFile(f.mcpTOML); err == nil && strings.Contains(string(b), "[mcp_servers.team]") {
			return f.mcpTOML
		}
	}
	if f.yamlFile != "" {
		if b, err := os.ReadFile(f.yamlFile); err == nil {
			var doc struct {
				Servers map[string]any `yaml:"mcp_servers"`
			}
			if yaml.Unmarshal(b, &doc) == nil {
				if _, ok := doc.Servers["team"]; ok {
					return f.yamlFile
				}
			}
		}
	}
	return ""
}

func checkAgent(agent, cwd string) []check {
	f := agentLayout(agent, cwd)
	hooksName, mcpName := agent+" hooks", agent+" MCP"
	if st, err := os.Stat(f.dir); err != nil || !st.IsDir() {
		// project-level wiring can exist without a user directory (claude)
		if agent != "claude" {
			return []check{ok(agent, f.dir+" not found: "+agent+" is not used on this machine (skipped)")}
		}
	}
	install := fmt.Sprintf("teamx install --agent %s", agent)
	var out []check
	a, _ := adapter.Get(agent)
	byEvent, files := hookCommands(f)
	switch {
	case len(byEvent) == 0:
		detail := "no teamx hooks found"
		if len(files) > 0 {
			detail += " in " + strings.Join(files, ", ")
		}
		out = append(out, warn(hooksName, detail, install))
	default:
		var missing []string
		for _, e := range a.NativeEvents() {
			if len(byEvent[e]) == 0 && e != editEvent[agent] {
				missing = append(missing, e)
			}
		}
		sort.Strings(missing)
		bin := hookBinary(byEvent, f.mark)
		switch {
		case bin != "" && !fileExists(bin):
			out = append(out, fail(hooksName, "hooks call "+bin+", which no longer exists",
				"reinstall with the current binary: "+install))
		case len(missing) > 0:
			total := len(a.NativeEvents()) - 1 // the edit hook is checked on its own line
			out = append(out, warn(hooksName, fmt.Sprintf("%d of %d session events wired, missing %s",
				total-len(missing), total, strings.Join(missing, ", ")), install))
		default:
			out = append(out, ok(hooksName, fmt.Sprintf("session events wired (%s), binary %s",
				strings.Join(files, ", "), bin)))
		}
		// the edit hook came with v0.2: hooks installed by an older teamx lack it
		if e := editEvent[agent]; len(byEvent[e]) == 0 {
			out = append(out, warn(agent+" edit hook", e+" is not wired: overlaps with teammates' edits are "+
				"not reported (the hook came with teamx v0.2; older installs lack it)", "reinstall: "+install))
		} else {
			out = append(out, ok(agent+" edit hook", e+" wired: edited files are reported, overlaps come back"))
		}
	}
	if where := mcpConfigured(agent, f); where != "" {
		out = append(out, ok(mcpName, "team tools configured in "+where))
	} else {
		out = append(out, warn(mcpName, "the teamx MCP server is not configured: the agent has no team_* tools", install))
	}
	return out
}

// editEvent is the native hook that reports edited files (overlaps), per agent.
var editEvent = map[string]string{"claude": "PostToolUse", "codex": "PostToolUse", "hermes": "post_tool_call"}

// checkPrivate shows whether sessions started here are private: they read the team, publish nothing.
func checkPrivate(cwd string) check {
	if why := privacy.Why(cwd, ident.Repo(cwd)); why != "" {
		return ok("private mode", "on here ("+why+"): sessions read the team's context but publish nothing, "+
			"and ask, reply and remember are refused")
	}
	return ok("private mode", "off here: sessions publish their goal, progress and decisions to the team "+
		"(TEAMX_PRIVATE=1, private_repos or private_paths turn it on)")
}

// hookBinary is the executable named by the first teamx hook command.
func hookBinary(byEvent map[string][]string, mark string) string {
	events := make([]string, 0, len(byEvent))
	for e := range byEvent {
		events = append(events, e)
	}
	sort.Strings(events)
	for _, e := range events {
		cmd := byEvent[e][0]
		i := strings.Index(cmd, mark)
		if i < 0 {
			continue
		}
		return strings.Trim(strings.TrimSpace(cmd[:i]), `'"`)
	}
	return ""
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// ---------------------------------------------------------------- spool, breaker

func spoolCount(dir string) (n int, oldest time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, time.Time{}
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || strings.HasSuffix(name, ".tmp") || name == ".server-down" {
			continue
		}
		if !strings.HasSuffix(name, ".json") && !strings.Contains(name, ".sending-") {
			continue
		}
		n++
		if info, err := e.Info(); err == nil && (oldest.IsZero() || info.ModTime().Before(oldest)) {
			oldest = info.ModTime()
		}
	}
	return n, oldest
}

func checkSpool() check {
	dir := spool.Dir()
	n, oldest := spoolCount(dir)
	if n == 0 {
		return ok("spool", "no events waiting ("+dir+")")
	}
	detail := fmt.Sprintf("%d %s waiting in %s, oldest %s", n, plural(n, "event", "events"), dir, ago(time.Since(oldest)))
	return warn("spool", detail, "deliver them with `teamx spool flush` (needs the server); events older than 7 days are dropped")
}

func checkBreaker() check {
	url, left := hook.DownStatus()
	if left <= 0 {
		return ok("circuit breaker", "not tripped: hooks try the server on every event")
	}
	return warn("circuit breaker", fmt.Sprintf("hooks skip %s for another %ds after it failed to answer", url, int(left.Seconds())),
		"fix the server first (see the server line), then it clears itself; to clear now remove "+filepath.Join(spool.Dir(), ".server-down"))
}
