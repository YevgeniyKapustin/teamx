package hermes

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/enyonee/teamx/internal/api"
)

// payloads follow Hermes 0.23.1 agent/shell_hooks.py: {"hook_event_name", "tool_name",
// "tool_input", "session_id", "cwd", "profile", "extra": {hook kwargs}}.
func pl(event, sid string, extra map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"hook_event_name": event, "tool_name": nil, "tool_input": nil,
		"session_id": sid, "cwd": "/proc-cwd", "profile": "default", "extra": extra})
	return b
}

// newState creates a minimal state.db with the columns teamx reads.
func newState(t *testing.T) *sql.DB {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	db, err := sql.Open("sqlite", filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`CREATE TABLE sessions (id TEXT PRIMARY KEY, source TEXT NOT NULL, parent_session_id TEXT, cwd TEXT)`,
		`CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, role TEXT NOT NULL,
			content TEXT, timestamp REAL NOT NULL, active INTEGER NOT NULL DEFAULT 1)`,
		`INSERT INTO sessions VALUES ('s1','cli',NULL,'/project'), ('c1','cli','s1','/project')`,
		`INSERT INTO messages(session_id,role,content,timestamp,active) VALUES
			('s1','system','sys',1,1), ('s1','user','plan the release',2,1), ('s1','tool','{"out":"x"}',3,1),
			('s1','assistant','Release plan ready. token gh` + `p_abcdefghijklmnopqrstuvwxyz0123',4,1),
			('s1','user','old compacted turn',5,0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestParseAll(t *testing.T) {
	newState(t)
	a := Adapter{}

	evs, err := a.ParseAll("pre_llm_call", pl("pre_llm_call", "s1", map[string]any{
		"task_id": "t", "turn_id": "u1", "user_message": "plan the release", "conversation_history": []any{},
		"is_first_turn": true, "model": "m", "platform": "cli", "parent_session_id": "", "sender_id": ""}))
	if err != nil || len(evs) != 2 || evs[0].Type != api.SessionStart || evs[1].Type != api.Prompt ||
		evs[1].Text != "plan the release" || evs[0].Cwd != "/project" {
		t.Fatalf("first turn: %+v %v", evs, err)
	}
	evs, _ = a.ParseAll("pre_llm_call", pl("pre_llm_call", "s1", map[string]any{
		"user_message":  []any{map[string]any{"type": "text", "text": "look"}, map[string]any{"type": "image_url"}},
		"is_first_turn": false}))
	if len(evs) != 1 || evs[0].Type != api.Prompt || evs[0].Text != "look" {
		t.Fatalf("later turn: %+v", evs)
	}
	// a delegated child agent: by kwarg or by its row in state.db
	for _, in := range []struct {
		event string
		input []byte
	}{
		{"pre_llm_call", pl("pre_llm_call", "c9", map[string]any{"user_message": "x", "parent_session_id": "s1"})},
		{"post_llm_call", pl("post_llm_call", "c1", map[string]any{"assistant_response": "x"})},
		{"on_session_finalize", pl("on_session_finalize", "c1", nil)},
	} {
		if evs, err := a.ParseAll(in.event, in.input); len(evs) != 0 || err != nil {
			t.Fatalf("child session reported: %+v %v", evs, err)
		}
	}

	e, err := a.Parse("post_llm_call", pl("post_llm_call", "s1", map[string]any{
		"assistant_response": "Done.\nDecision: ship on Friday",
		"conversation_history": []any{
			map[string]any{"role": "system", "content": "sys"},
			map[string]any{"role": "user", "content": "plan it"},
			map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": "1"}}},
			map[string]any{"role": "tool", "content": "tool output"},
			map[string]any{"role": "assistant", "content": "Done."},
		}}))
	if err != nil || e.Type != api.TurnEnd || !strings.HasPrefix(e.Text, "Done.") ||
		e.Transcript != "USER: plan it\nASSISTANT: Done." {
		t.Fatalf("turn end: %+v %v", e, err)
	}

	e, _ = a.Parse("subagent_stop", pl("subagent_stop", "s1", map[string]any{
		"parent_session_id": "s1", "parent_turn_id": "u1", "child_session_id": "c1", "child_role": "leaf",
		"child_summary": "found 3 callers", "child_status": "completed", "tool_call_history": []any{}, "duration_ms": 5}))
	if e.Type != api.SubagentDone || e.SessionID != "s1" || e.AgentType != "leaf" || e.AgentID != "c1" || e.Text != "found 3 callers" {
		t.Fatalf("subagent: %+v", e)
	}
	e, _ = a.Parse("subagent_stop", pl("subagent_stop", "s1", map[string]any{"child_summary": "x", "child_status": "failed"}))
	if e.AgentType != "subagent" || e.Text != "[failed] x" {
		t.Fatalf("subagent defaults: %+v", e)
	}

	e, _ = a.Parse("on_session_finalize", pl("on_session_finalize", "s1", map[string]any{"platform": "cli", "reason": "session_boundary"}))
	if e.Type != api.SessionEnd || e.Reason != "session_boundary" ||
		e.Transcript != "USER: plan the release\nASSISTANT: Release plan ready. token [REDACTED:github-token]" {
		t.Fatalf("finalize: %+v", e)
	}

	for _, n := range []string{"on_session_start", "on_session_end"} {
		if evs, err := a.ParseAll(n, pl(n, "s1", nil)); len(evs) != 0 || err != nil {
			t.Fatalf("%s must be ignored: %+v %v", n, evs, err)
		}
	}
	if _, err := a.ParseAll("bogus", pl("bogus", "s1", nil)); err == nil {
		t.Fatal("unknown event accepted")
	}
	if _, err := a.ParseAll("pre_llm_call", []byte("nope")); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestParseWithoutStateDB(t *testing.T) {
	t.Setenv("HERMES_HOME", t.TempDir())
	e, err := Adapter{}.Parse("on_session_finalize", pl("on_session_finalize", "s1", map[string]any{}))
	if err != nil || e.Type != api.SessionEnd || e.Transcript != "" || e.Cwd != "/proc-cwd" {
		t.Fatalf("%+v %v", e, err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HERMES_HOME"), "state.db")); !os.IsNotExist(err) {
		t.Fatal("reading must not create state.db")
	}
}

func TestRender(t *testing.T) {
	a := Adapter{}
	var v map[string]string
	out := a.Render("pre_llm_call", api.EventResponse{Context: "team <ctx>"})
	if err := json.Unmarshal(out, &v); err != nil || v["context"] != "team <ctx>" || len(v) != 1 {
		t.Fatalf("%s %v", out, err)
	}
	if a.Render("post_llm_call", api.EventResponse{Context: "x"}) != nil || a.Render("pre_llm_call", api.EventResponse{}) != nil {
		t.Fatal("unexpected output")
	}
}

// Hermes has no channel to the person: a notice alone prints nothing.
func TestRenderNoticeUnsupported(t *testing.T) {
	if out := (Adapter{}).Render("pre_llm_call", api.EventResponse{Notice: "n"}); out != nil {
		t.Fatalf("%s", out)
	}
}
