package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/enyonee/teamx/internal/api"
)

// Recorded-shape inputs follow the Codex 0.170.0 hook input schemas
// (codex-rs/hooks/schema/generated/*.command.input.schema.json).
func TestParse(t *testing.T) {
	a := Adapter{}
	cases := []struct {
		native, input string
		check         func(*api.Event) bool
	}{
		{"SessionStart", `{"session_id":"s1","transcript_path":null,"cwd":"/w","hook_event_name":"SessionStart","model":"gpt-5","permission_mode":"default","source":"resume"}`,
			func(e *api.Event) bool { return e.Type == api.SessionStart && e.Source == "resume" && e.Cwd == "/w" }},
		{"UserPromptSubmit", `{"session_id":"s1","turn_id":"t1","transcript_path":null,"cwd":"/w","hook_event_name":"UserPromptSubmit","model":"gpt-5","permission_mode":"default","prompt":"do it"}`,
			func(e *api.Event) bool { return e.Type == api.Prompt && e.Text == "do it" }},
		{"Stop", `{"session_id":"s1","turn_id":"t1","transcript_path":null,"cwd":"/w","hook_event_name":"Stop","model":"gpt-5","permission_mode":"default","last_assistant_message":"done","stop_hook_active":false}`,
			func(e *api.Event) bool { return e.Type == api.TurnEnd && e.Text == "done" }},
		{"SubagentStop", `{"session_id":"s1","agent_id":"a7","agent_type":"explorer","agent_transcript_path":null,"transcript_path":null,"last_assistant_message":"found it","turn_id":"t1","cwd":"/w","hook_event_name":"SubagentStop","model":"gpt-5","permission_mode":"default","stop_hook_active":false}`,
			func(e *api.Event) bool {
				return e.Type == api.SubagentDone && e.AgentType == "explorer" && e.AgentID == "a7" && e.Text == "found it"
			}},
		{"SubagentStop", `{"session_id":"s1","agent_id":"a8","agent_type":"","last_assistant_message":"x"}`,
			func(e *api.Event) bool { return e.Type == api.SubagentDone && e.AgentType == "subagent" }},
		{"SessionEnd", `{"session_id":"s1","transcript_path":null,"cwd":"/w","hook_event_name":"SessionEnd","reason":"other"}`,
			func(e *api.Event) bool { return e.Type == api.SessionEnd && e.Reason == "other" }},
	}
	for _, c := range cases {
		e, err := a.Parse(c.native, []byte(c.input))
		if err != nil || e == nil || e.SessionID != "s1" || !c.check(e) {
			t.Fatalf("%s: %+v %v", c.native, e, err)
		}
	}
	// a prompt inside a subagent thread carries agent_id and is not a team event
	if e, err := a.Parse("UserPromptSubmit", []byte(`{"session_id":"s1","agent_id":"a7","prompt":"sub task"}`)); e != nil || err != nil {
		t.Fatalf("subagent prompt not dropped: %+v %v", e, err)
	}
	if _, err := a.Parse("Bogus", []byte(`{}`)); err == nil {
		t.Fatal("unknown event accepted")
	}
	if _, err := a.Parse("Stop", []byte(`nope`)); err == nil {
		t.Fatal("garbage accepted")
	}
	if !a.Deferred("SessionEnd") || a.Deferred("Stop") {
		t.Fatal("only SessionEnd is deferred")
	}
}

func TestRender(t *testing.T) {
	a := Adapter{}
	var v struct {
		H struct {
			Name string `json:"hookEventName"`
			Ctx  string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	out := a.Render("SessionStart", api.EventResponse{Context: "team <digest> & more"})
	if err := json.Unmarshal(out, &v); err != nil || v.H.Name != "SessionStart" || v.H.Ctx != "team <digest> & more" {
		t.Fatalf("%s %v", out, err)
	}
	// Stop must print nothing: a decision:block there would continue the model's turn
	if a.Render("Stop", api.EventResponse{Context: "x"}) != nil || a.Render("UserPromptSubmit", api.EventResponse{}) != nil {
		t.Fatal("unexpected output")
	}
}

const rollout = `{"timestamp":"2026-12-09T11:51:44Z","type":"session_meta","payload":{"id":"T1","session_id":"T1","cwd":"/w","originator":"codex_cli_rs","cli_version":"0.170.0","source":"cli","thread_source":"user"}}
{"timestamp":"2026-12-09T11:51:45Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"You are Codex"}]}}
{"timestamp":"2026-12-09T11:51:45Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions\nrules"},{"type":"input_text","text":"<environment_context>cwd</environment_context>"}]}}
{"timestamp":"2026-12-09T11:51:46Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix the login bug, token gh` + `p_abcdefghijklmnopqrstuvwxyz0123"}]}}
{"timestamp":"2026-12-09T11:51:47Z","type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"thinking"}]}}
{"timestamp":"2026-12-09T11:51:48Z","type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"cmd\":\"cat secret\"}"}}
{"timestamp":"2026-12-09T11:51:49Z","type":"response_item","payload":{"type":"function_call_output","output":"secret output"}}
not json
{"timestamp":"2026-12-09T11:51:50Z","type":"event_msg","payload":{"type":"task_complete"}}
{"timestamp":"2026-12-09T11:51:51Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Fixed the session check."}]}}
`

func TestTranscriptExcerpt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	dir := filepath.Join(home, "sessions", "2026", "12", "09")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rollout-2026-12-09T11-51-44-T1.jsonl")
	if err := os.WriteFile(p, []byte(rollout), 0o600); err != nil {
		t.Fatal(err)
	}
	ex := TranscriptExcerpt(p)
	want := "USER: fix the login bug, token [REDACTED"
	if !strings.HasPrefix(ex, want) || !strings.HasSuffix(ex, "ASSISTANT: Fixed the session check.") {
		t.Fatalf("excerpt:\n%s", ex)
	}
	for _, bad := range []string{"AGENTS.md", "environment_context", "You are Codex", "thinking", "secret", "ghp_"} {
		if strings.Contains(ex, bad) {
			t.Fatalf("excerpt leaks %q:\n%s", bad, ex)
		}
	}
	// transcript_path null: the rollout is found by the thread id
	e, err := Adapter{}.Parse("Stop", []byte(`{"session_id":"T1","transcript_path":null,"last_assistant_message":"ok"}`))
	if err != nil || e.Transcript != ex {
		t.Fatalf("lookup by id: %q %v", e.Transcript, err)
	}
	if TranscriptExcerpt("") != "" || TranscriptExcerpt(filepath.Join(home, "missing")) != "" {
		t.Fatal("missing transcript")
	}
	if transcriptPath(hookInput{SessionID: "../*"}) != "" {
		t.Fatal("glob characters in a session id")
	}
}

// The notice goes to the person as systemMessage, with or without context, only on the events
// that show it; no notice, no systemMessage.
func TestRenderNotice(t *testing.T) {
	a := Adapter{}
	for _, ev := range []string{"SessionStart", "UserPromptSubmit"} {
		var v map[string]any
		if err := json.Unmarshal(a.Render(ev, api.EventResponse{Context: "c", Notice: "teamx: question #1"}), &v); err != nil {
			t.Fatal(err)
		}
		if v["systemMessage"] != "teamx: question #1" || v["hookSpecificOutput"] == nil {
			t.Fatalf("%s: %v", ev, v)
		}
		v = nil
		_ = json.Unmarshal(a.Render(ev, api.EventResponse{Notice: "n"}), &v)
		if v["systemMessage"] != "n" || v["hookSpecificOutput"] != nil {
			t.Fatalf("%s notice only: %v", ev, v)
		}
		if out := a.Render(ev, api.EventResponse{Context: "c"}); strings.Contains(string(out), "systemMessage") {
			t.Fatalf("%s: systemMessage without a notice: %s", ev, out)
		}
	}
	if a.Render("Stop", api.EventResponse{Notice: "n"}) != nil {
		t.Fatal("Stop must print nothing")
	}
}
