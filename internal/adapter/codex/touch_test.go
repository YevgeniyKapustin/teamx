package codex

import (
	"reflect"
	"testing"

	"github.com/enyonee/teamx/internal/api"
)

const patch = "*** Begin Patch\n*** Add File: docs/new.md\n+hi\n*** Update File: internal/x.go\n*** Move to: internal/y.go\n@@\n-a\n+b\n" +
	"*** Delete File: old.txt\n*** Update File: internal/x.go\n*** End Patch\n"

func TestPatchPaths(t *testing.T) {
	want := []string{"docs/new.md", "internal/x.go", "internal/y.go", "old.txt"}
	if got := PatchPaths(patch); !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	if got := PatchPaths("no patch"); got != nil {
		t.Fatalf("%q", got)
	}
}

// PostToolUse input shaped by codex-rs/hooks/schema/generated/post-tool-use.command.input.schema.json
// (0.170.0); apply_patch sends {"command": <patch>} (codex-rs/core/src/tools/handlers/apply_patch.rs).
func TestParsePostToolUse(t *testing.T) {
	in := `{"session_id":"th1","turn_id":"t1","transcript_path":null,"cwd":"/repo","hook_event_name":"PostToolUse",
		"model":"gpt-5","permission_mode":"default","tool_name":"apply_patch","tool_use_id":"c1",
		"tool_input":{"command":` + quote(patch) + `},"tool_response":"Success"}`
	ev, err := Adapter{}.Parse("PostToolUse", []byte(in))
	if err != nil || ev == nil || ev.Type != api.Touch || ev.SessionID != "th1" || ev.Cwd != "/repo" || len(ev.Paths) != 4 {
		t.Fatalf("%+v %v", ev, err)
	}
	if ev, err := (Adapter{}).Parse("PostToolUse", []byte(`{"session_id":"th1","tool_name":"Bash","tool_input":{"command":"ls"}}`)); ev != nil || err != nil {
		t.Fatalf("%+v %v", ev, err)
	}
	if out := (Adapter{}).Render("PostToolUse", api.EventResponse{Context: "c", Notice: "n"}); len(out) == 0 {
		t.Fatal("no output")
	}
}

func quote(s string) string {
	b := []byte{'"'}
	for _, r := range s {
		switch r {
		case '\n':
			b = append(b, '\\', 'n')
		case '"', '\\':
			b = append(b, '\\', byte(r))
		default:
			b = append(b, string(r)...)
		}
	}
	return string(append(b, '"'))
}
