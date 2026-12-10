package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/enyonee/teamx/internal/adapter"
	"github.com/enyonee/teamx/internal/api"
)

func TestParsePostToolUse(t *testing.T) {
	a := Adapter{}
	cases := []struct {
		in   string
		want []string
	}{
		{`{"session_id":"s","cwd":"/r","tool_name":"Edit","tool_input":{"file_path":"/r/a.go","old_string":"x"}}`, []string{"/r/a.go"}},
		{`{"session_id":"s","cwd":"/r","tool_name":"Write","tool_input":{"file_path":"b.go","content":"x"}}`, []string{"b.go"}},
		{`{"session_id":"s","cwd":"/r","tool_name":"NotebookEdit","tool_input":{"notebook_path":"/r/n.ipynb"}}`, []string{"/r/n.ipynb"}},
	}
	for _, c := range cases {
		ev, err := a.Parse("PostToolUse", []byte(c.in))
		if err != nil || ev == nil || ev.Type != api.Touch || ev.SessionID != "s" || ev.Cwd != "/r" || !reflect.DeepEqual(ev.Paths, c.want) {
			t.Fatalf("%s: %+v %v", c.in, ev, err)
		}
	}
	if ev, err := a.Parse("PostToolUse", []byte(`{"session_id":"s","tool_name":"Bash","tool_input":{"command":"ls"}}`)); ev != nil || err != nil {
		t.Fatalf("no file: %+v %v", ev, err)
	}
}

func TestRenderPostToolUse(t *testing.T) {
	out := Adapter{}.Render("PostToolUse", api.EventResponse{Context: "ctx", Notice: "teamx: overlap"})
	var v struct {
		H   map[string]string `json:"hookSpecificOutput"`
		Msg string            `json:"systemMessage"`
	}
	if err := json.Unmarshal(out, &v); err != nil || v.H["hookEventName"] != "PostToolUse" || v.H["additionalContext"] != "ctx" ||
		v.Msg != "teamx: overlap" {
		t.Fatalf("%s %v", out, err)
	}
	if out := (Adapter{}).Render("PostToolUse", api.EventResponse{}); out != nil {
		t.Fatalf("empty: %s", out)
	}
}

func TestInstallPostToolUseMatcher(t *testing.T) {
	noClaudeCLI(t)
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	if _, err := (Adapter{}).Install(adapter.InstallOptions{Scope: "user", Binary: absBin("/opt/teamx")}); err != nil {
		t.Fatal(err)
	}
	s := readJSON(t, filepath.Join(dir, "settings.json"))
	groups := s["hooks"].(map[string]any)["PostToolUse"].([]any)
	g := groups[0].(map[string]any)
	if len(groups) != 1 || g["matcher"] != EditTools || g["hooks"].([]any)[0].(map[string]any)["command"] != hookCommand(absBin("/opt/teamx"), "PostToolUse") {
		t.Fatalf("%+v", groups)
	}
	if _, err := (Adapter{}).Uninstall(adapter.InstallOptions{Scope: "user", Binary: absBin("/opt/teamx")}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	if string(b) != "" && json.Valid(b) {
		if _, ok := readJSON(t, filepath.Join(dir, "settings.json"))["hooks"]; ok {
			t.Fatalf("hooks left: %s", b)
		}
	}
}
