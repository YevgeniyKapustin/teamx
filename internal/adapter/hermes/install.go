package hermes

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/enyonee/teamx/internal/adapter"
	"github.com/enyonee/teamx/internal/cmdline"
	"github.com/enyonee/teamx/internal/jsonfile"
)

// Wiring (user scope: the HERMES_HOME in effect, ~/.hermes by default; run once per profile):
//
//	config.yaml                 hooks.<event>: [{command, timeout}] and mcp_servers.team
//	shell-hooks-allowlist.json  one approval per (event, command): without it Hermes asks on a
//	                            TTY and silently skips the hook elsewhere (gateway, cron)
//	shell-hooks-allowlist.json.teamx-created
//	                            present when install created the allowlist: uninstall then
//	                            removes it if nothing but our approvals was in it
//
// Our entries are recognised by their command and replaced, never duplicated. The YAML is
// edited as a node tree, so other keys and comments survive (indentation is normalised).
const (
	mcpName   = "team"
	hookMark  = " hook --agent hermes "
	allowFile = "shell-hooks-allowlist.json"
	// createdSuffix marks (next to the allowlist) that install created the allowlist
	createdSuffix = ".teamx-created"
)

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

func paths(o adapter.InstallOptions) (config, allow string, err error) {
	if o.Scope != "" && o.Scope != "user" {
		return "", "", fmt.Errorf("the hermes adapter installs into HERMES_HOME only (scope %q is not supported)", o.Scope)
	}
	h := hermesHome()
	return filepath.Join(h, "config.yaml"), filepath.Join(h, allowFile), nil
}

// ---------------------------------------------------------------- YAML node helpers

func scalar(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }

func intNode(n int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(n)}
}

func mapping(kv ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: kv}
}

func get(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func set(m *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = v
			return
		}
	}
	m.Content = append(m.Content, scalar(key), v)
}

func del(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

type yamlDoc struct {
	path     string
	original []byte
	doc      *yaml.Node
	mode     os.FileMode
}

func loadYAML(p string) (*yamlDoc, error) {
	d := &yamlDoc{path: p, mode: 0o600}
	b, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		d.original = b
		if st, err := os.Stat(p); err == nil {
			d.mode = st.Mode().Perm()
		}
	}
	var doc yaml.Node
	if len(bytes.TrimSpace(b)) > 0 {
		if err := yaml.Unmarshal(b, &doc); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{mapping()}}
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: a YAML mapping is expected at the top level", p)
	}
	d.doc = &doc
	return d, nil
}

func (d *yamlDoc) root() *yaml.Node { return d.doc.Content[0] }

func encode(n *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	err := enc.Close()
	return buf.Bytes(), err
}

// save writes the document when it differs semantically-and-textually from what was loaded
// (the loaded file re-encoded), with a backup and an atomic replace.
func (d *yamlDoc) save(dryRun bool, changes *[]string) error {
	out, err := encode(d.doc)
	if err != nil {
		return err
	}
	if d.original != nil {
		if again, err := loadYAML(d.path); err == nil {
			if before, err := encode(again.doc); err == nil && bytes.Equal(before, out) {
				return nil
			}
		}
	}
	if dryRun {
		*changes = append(*changes, "would update "+d.path)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(d.path), 0o700); err != nil {
		return err
	}
	return jsonfile.Replace(d.path, d.original, out, d.mode, changes)
}

// stripHooks removes teamx entries from every event list of the hooks mapping. With prune, a
// list (and the mapping) left empty is removed; install keeps them in place so a reinstall
// does not move keys around.
func stripHooks(root *yaml.Node, prune bool) {
	hooks := get(root, "hooks")
	if hooks == nil || hooks.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(hooks.Content); {
		seq := hooks.Content[i+1]
		if seq.Kind != yaml.SequenceNode {
			i += 2
			continue
		}
		var keep []*yaml.Node
		for _, item := range seq.Content {
			if c := get(item, "command"); c != nil && strings.Contains(c.Value, hookMark) {
				continue
			}
			keep = append(keep, item)
		}
		if prune && len(keep) == 0 && len(seq.Content) > 0 {
			hooks.Content = append(hooks.Content[:i], hooks.Content[i+2:]...)
			continue
		}
		seq.Content = keep
		i += 2
	}
	if prune && len(hooks.Content) == 0 {
		del(root, "hooks")
	}
}

func isOurMCP(n *yaml.Node) bool {
	cmd := get(n, "command")
	args := get(n, "args")
	return cmd != nil && strings.Contains(filepath.Base(cmd.Value), "teamx") &&
		args != nil && args.Kind == yaml.SequenceNode && len(args.Content) > 0 && args.Content[0].Value == "mcp"
}

// ---------------------------------------------------------------- allowlist

// isoUTC formats a time as Hermes' script_mtime_iso does: datetime.fromtimestamp(
// os.path.getmtime(p), UTC).isoformat(). getmtime is a float (seconds + nanoseconds*1e-9) that
// fromtimestamp rounds half-to-even to microseconds; Hermes compares the text, so it must match.
func isoUTC(t time.Time) string {
	f := float64(t.Unix()) + float64(t.Nanosecond())*1e-9
	sec := math.Floor(f)
	us := math.RoundToEven((f - sec) * 1e6)
	if us >= 1e6 {
		sec++
		us -= 1e6
	}
	out := time.Unix(int64(sec), int64(us)*1000).UTC()
	if us == 0 { // isoformat drops a zero fraction
		return out.Format("2006-01-02T15:04:05Z")
	}
	return out.Format("2006-01-02T15:04:05.000000Z")
}

func ourApproval(e any) bool {
	m, ok := e.(map[string]any)
	cmd, _ := m["command"].(string)
	return ok && strings.Contains(cmd, hookMark)
}

// Install implements adapter.Adapter.
func (Adapter) Install(o adapter.InstallOptions) ([]string, error) {
	if !filepath.IsAbs(o.Binary) {
		return nil, fmt.Errorf("binary path must be absolute: %q", o.Binary)
	}
	if _, err := cmdline.Executable(o.Binary); err != nil {
		return nil, err
	}
	cfgPath, allowPath, err := paths(o)
	if err != nil {
		return nil, err
	}
	cfg, err := loadYAML(cfgPath)
	if err != nil {
		return nil, err
	}
	root := cfg.root()
	servers := get(root, "mcp_servers")
	if servers != nil && servers.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: mcp_servers is not a mapping", cfgPath)
	}
	if ex := get(servers, mcpName); ex != nil && !isOurMCP(ex) {
		return nil, fmt.Errorf("%s: an unrelated MCP server named %q exists; not overwriting it", cfgPath, mcpName)
	}
	if h := get(root, "hooks"); h != nil && h.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: hooks is not a mapping", cfgPath)
	}
	stripHooks(root, false)
	hooks := get(root, "hooks")
	if hooks == nil {
		hooks = mapping()
		set(root, "hooks", hooks)
	}
	for _, e := range hookEvents {
		seq := get(hooks, e.Name)
		if seq == nil || seq.Kind != yaml.SequenceNode {
			seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			set(hooks, e.Name, seq)
		}
		entry := mapping(scalar("command"), scalar(hookCommand(o.Binary, e.Name)), scalar("timeout"), intNode(e.Timeout))
		if e.Matcher != "" {
			entry.Content = append(entry.Content, scalar("matcher"), scalar(e.Matcher))
		}
		seq.Content = append(seq.Content, entry)
	}
	if servers == nil {
		servers = mapping()
		set(root, "mcp_servers", servers)
	}
	set(servers, mcpName, mapping(scalar("command"), scalar(o.Binary),
		scalar("args"), &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle,
			Content: []*yaml.Node{scalar("mcp"), scalar("--agent"), scalar("hermes")}},
		scalar("timeout"), intNode(60), scalar("connect_timeout"), intNode(30)))

	var changes []string
	if err := cfg.save(o.DryRun, &changes); err != nil {
		return changes, err
	}

	allow, err := jsonfile.Load(allowPath)
	if err != nil {
		return changes, err
	}
	var mtime any
	if st, err := os.Stat(o.Binary); err == nil {
		mtime = isoUTC(st.ModTime())
	}
	list, _ := allow.Data["approvals"].([]any)
	var keep []any
	have := map[string]bool{}
	for _, e := range list {
		if ourApproval(e) {
			m := e.(map[string]any)
			ev, _ := m["event"].(string)
			cmd, _ := m["command"].(string)
			if cmd != hookCommand(o.Binary, ev) || have[ev] || m["script_mtime_at_approval"] != mtime {
				continue // a stale binary path or build, or a duplicate: approved anew below
			}
			have[ev] = true
		}
		keep = append(keep, e)
	}
	for _, e := range hookEvents {
		if !have[e.Name] {
			keep = append(keep, map[string]any{"event": e.Name, "command": hookCommand(o.Binary, e.Name),
				"approved_at": isoUTC(time.Now()), "script_mtime_at_approval": mtime})
		}
	}
	allow.Data["approvals"] = keep
	if !allow.Exists() && !o.DryRun {
		// remembered so that uninstall removes the file again
		if err := os.MkdirAll(filepath.Dir(allowPath), 0o700); err != nil {
			return changes, err
		}
		if err := os.WriteFile(allowPath+createdSuffix, nil, 0o600); err != nil {
			return changes, err
		}
	}
	if err := allow.Save(o.DryRun, &changes); err != nil {
		return changes, err
	}
	changes = append(changes, "check with: hermes hooks list   (MCP tools appear in new sessions)")
	return changes, nil
}

// Uninstall implements adapter.Adapter.
func (Adapter) Uninstall(o adapter.InstallOptions) ([]string, error) {
	cfgPath, allowPath, err := paths(o)
	if err != nil {
		return nil, err
	}
	var changes []string
	if _, err := os.Stat(cfgPath); err == nil {
		cfg, err := loadYAML(cfgPath)
		if err != nil {
			return nil, err
		}
		root := cfg.root()
		stripHooks(root, true)
		if servers := get(root, "mcp_servers"); servers != nil && isOurMCP(get(servers, mcpName)) {
			del(servers, mcpName)
			if len(servers.Content) == 0 {
				del(root, "mcp_servers")
			}
		}
		if err := cfg.save(o.DryRun, &changes); err != nil {
			return changes, err
		}
	}
	allow, err := jsonfile.Load(allowPath)
	if err != nil {
		return changes, err
	}
	if list, ok := allow.Data["approvals"].([]any); ok && allow.Exists() {
		keep := []any{}
		for _, e := range list {
			if !ourApproval(e) {
				keep = append(keep, e)
			}
		}
		allow.Data["approvals"] = keep
		_, mark := os.Stat(allowPath + createdSuffix)
		if mark == nil && len(keep) == 0 && len(allow.Data) == 1 {
			// install created the file and nothing else was added to it
			if o.DryRun {
				return append(changes, "would remove "+allowPath), nil
			}
			if err := os.Remove(allowPath); err != nil {
				return changes, err
			}
			changes = append(changes, "removed "+allowPath)
		} else if err := allow.Save(o.DryRun, &changes); err != nil {
			return changes, err
		}
	}
	if !o.DryRun {
		if err := os.Remove(allowPath + createdSuffix); err != nil && !os.IsNotExist(err) {
			return changes, err
		}
	}
	return changes, nil
}
