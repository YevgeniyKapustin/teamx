package mcp

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/enyonee/teamx/internal/api"
	"github.com/enyonee/teamx/internal/client"
	"github.com/enyonee/teamx/internal/core"
	"github.com/enyonee/teamx/internal/server"
	"github.com/enyonee/teamx/internal/testpg"
)

func TestMCPHandoff(t *testing.T) {
	pool := testpg.Pool(t)
	svc := core.New(pool, core.Config{})
	srv := httptest.NewServer(server.Handler(svc, pool.Ping, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()
	c := &client.Client{URL: srv.URL, HTTP: srv.Client()}
	t.Setenv("TEAMX_REPO", "github.com/acme/app")
	t.Setenv("TEAMX_TASK", "LFS-9030")
	t.Setenv("TEAMX_USER_NAME", "Bob")
	t.Setenv("TEAMX_USER_EMAIL", "bob@example.com")
	alice := api.Actor{Name: "Alice", Email: "alice@example.com"}
	for _, e := range []api.Event{
		{Type: api.Prompt, Text: "Rework the overlap warnings"},
		{Type: api.Touch, Paths: []string{"internal/x.go"}},
		{Type: api.SessionEnd},
	} {
		e.SessionID, e.Actor, e.Repo, e.Task = "a1", alice, "github.com/acme/app", "LFS-9030"
		if _, err := svc.HandleEvent(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{Client: c, Cwd: t.TempDir(), Agent: "claude"}
	res := session(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"team_handoff","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"team_handoff","arguments":{"task":"LFS-1"}}}`)
	text := res[0].Result.Content[0].Text
	for _, want := range []string{dataOpen, `"goal": "Rework the overlap warnings"`, `"internal/x.go"`, `"user": "Alice"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("lacks %q: %s", want, text)
		}
	}
	if !strings.Contains(res[1].Result.Content[0].Text, `"handoffs": []`) {
		t.Fatalf("other task: %s", res[1].Result.Content[0].Text)
	}
}
