// Package hermes is the Hermes Agent adapter: shell hooks (config.yaml `hooks:`), context
// injection through pre_llm_call, and transcripts read from Hermes' SQLite state.db.
//
// Native events and how they map:
//
//	pre_llm_call         prompt; on the first turn of a session also session_start, because
//	                     Hermes' on_session_start cannot inject context. The answer
//	                     {"context": …} is added to the user message of the turn.
//	post_llm_call        turn_end (assistant_response; transcript from conversation_history)
//	subagent_stop        subagent_done (child_role, child_summary) in the parent session
//	on_session_finalize  session_end (CLI/TUI/gateway teardown). It may not fire on a crash;
//	                     the server then closes the session after --session-idle.
//
// on_session_end fires at the end of every TURN in Hermes (not of the session) and
// on_session_start cannot inject; both are accepted and ignored.
package hermes

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/enyonee/teamx/internal/adapter"
	"github.com/enyonee/teamx/internal/api"
	"github.com/enyonee/teamx/internal/redact"
)

const excerptRunes = 30_000

// hookEvents are the events install wires, with their hook timeouts in seconds.
var hookEvents = []struct {
	Name    string
	Timeout int
}{{"pre_llm_call", 10}, {"post_llm_call", 10}, {"subagent_stop", 10}, {"on_session_finalize", 10}}

// Adapter implements adapter.Adapter for Hermes Agent.
type Adapter struct{}

func init() { adapter.Register(Adapter{}) }

// Name implements adapter.Adapter.
func (Adapter) Name() string { return "hermes" }

// NativeEvents implements adapter.Adapter.
func (Adapter) NativeEvents() []string {
	var out []string
	for _, e := range hookEvents {
		out = append(out, e.Name)
	}
	return out
}

// payload is Hermes' shell-hook stdin: fixed top-level fields, the hook kwargs under extra.
type payload struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	Extra     struct {
		UserMessage         json.RawMessage   `json:"user_message"`
		AssistantResponse   json.RawMessage   `json:"assistant_response"`
		ConversationHistory []json.RawMessage `json:"conversation_history"`
		IsFirstTurn         bool              `json:"is_first_turn"`
		ParentSessionID     json.RawMessage   `json:"parent_session_id"`
		ChildSessionID      json.RawMessage   `json:"child_session_id"`
		ChildRole           json.RawMessage   `json:"child_role"`
		ChildSummary        json.RawMessage   `json:"child_summary"`
		ChildStatus         json.RawMessage   `json:"child_status"`
		Reason              json.RawMessage   `json:"reason"`
	} `json:"extra"`
}

// text renders a loosely typed Hermes value: a string, a list of content parts, or a part.
func text(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) == nil {
		var out []string
		for _, p := range parts {
			if t := strings.TrimSpace(text(p)); t != "" {
				out = append(out, t)
			}
		}
		return strings.Join(out, "\n")
	}
	var part struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &part) == nil && (part.Type == "" || part.Type == "text") {
		return part.Text
	}
	return ""
}

// Parse implements adapter.Adapter; it returns the last event of ParseAll.
func (a Adapter) Parse(native string, input []byte) (*api.Event, error) {
	evs, err := a.ParseAll(native, input)
	if err != nil || len(evs) == 0 {
		return nil, err
	}
	return evs[len(evs)-1], nil
}

// ParseAll implements adapter.MultiParser.
func (Adapter) ParseAll(native string, input []byte) ([]*api.Event, error) {
	var in payload
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, fmt.Errorf("hook input: %w", err)
	}
	switch native {
	case "on_session_start", "on_session_end":
		return nil, nil
	case "pre_llm_call", "post_llm_call", "subagent_stop", "on_session_finalize":
	default:
		return nil, fmt.Errorf("unknown Hermes event %q", native)
	}
	if in.SessionID == "" {
		return nil, nil
	}
	db := openState()
	defer db.close()
	info := db.session(in.SessionID)
	cwd := in.Cwd // the Hermes process directory; the session row knows the project directory
	if info.Cwd != "" {
		cwd = info.Cwd
	}
	ev := &api.Event{SessionID: in.SessionID, Cwd: cwd}
	// A delegated child agent runs its own session; its result reaches the team through the
	// parent's subagent_stop, so the child's own turns are not reported.
	child := text(in.Extra.ParentSessionID) != "" || info.Parent != ""
	switch native {
	case "pre_llm_call":
		if child {
			return nil, nil
		}
		ev.Type, ev.Text = api.Prompt, text(in.Extra.UserMessage)
		if in.Extra.IsFirstTurn {
			start := &api.Event{Type: api.SessionStart, SessionID: in.SessionID, Cwd: cwd, Source: "startup"}
			return []*api.Event{start, ev}, nil
		}
	case "post_llm_call":
		if child {
			return nil, nil
		}
		ev.Type, ev.Text = api.TurnEnd, text(in.Extra.AssistantResponse)
		ev.Transcript = historyExcerpt(in.Extra.ConversationHistory)
	case "subagent_stop":
		role := strings.TrimSpace(text(in.Extra.ChildRole))
		if role == "" {
			role = "subagent"
		}
		ev.Type, ev.AgentType, ev.AgentID = api.SubagentDone, role, text(in.Extra.ChildSessionID)
		ev.Text = text(in.Extra.ChildSummary)
		if st := text(in.Extra.ChildStatus); st != "" && st != "completed" {
			ev.Text = "[" + st + "] " + ev.Text
		}
	case "on_session_finalize":
		if child {
			return nil, nil
		}
		ev.Type, ev.Reason = api.SessionEnd, text(in.Extra.Reason)
		ev.Transcript = db.excerpt(in.SessionID)
	}
	return []*api.Event{ev}, nil
}

// Render implements adapter.Adapter: only pre_llm_call can inject. resp.Notice is not
// rendered: a Hermes shell hook has no channel to the person (stdout is context or a block,
// stderr goes to the debug log), so the inbox rule in the context asks the agent to show it.
func (Adapter) Render(native string, resp api.EventResponse) []byte {
	if native != "pre_llm_call" || strings.TrimSpace(resp.Context) == "" {
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]string{"context": resp.Context})
	return buf.Bytes()
}

// historyExcerpt turns OpenAI-style messages into USER:/ASSISTANT: lines (no tool traffic).
func historyExcerpt(history []json.RawMessage) string {
	var out []string
	for _, raw := range history {
		var m struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		if line := transcriptLine(m.Role, text(m.Content)); line != "" {
			out = append(out, line)
		}
	}
	return cut(strings.Join(out, "\n"))
}

func transcriptLine(role, content string) string {
	content = strings.TrimSpace(content)
	if content == "" {
		return ""
	}
	switch role {
	case "user":
		return "USER: " + content
	case "assistant":
		return "ASSISTANT: " + content
	}
	return ""
}

func cut(s string) string {
	r := []rune(redact.String(s))
	if len(r) > excerptRunes {
		r = r[len(r)-excerptRunes:]
	}
	return string(r)
}

// hermesHome is HERMES_HOME (set by Hermes for hooks and profiles), else ~/.hermes.
func hermesHome() string {
	if d := os.Getenv("HERMES_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hermes")
}
