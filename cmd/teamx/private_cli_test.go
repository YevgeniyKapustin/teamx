package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enyonee/teamx/internal/client"
)

// In a private directory the commands that send something to the team are refused before any
// request; reading commands still reach the server.
func TestPeopleCommandsPrivate(t *testing.T) {
	var posts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			posts++
		}
		_, _ = w.Write([]byte(`{"to_me":[],"from_me":[]}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("TEAMX_PRIVATE", "1")
	t.Setenv("TEAMX_CONFIG", "")
	t.Setenv("TEAMX_USER_NAME", "Alice")
	t.Setenv("TEAMX_USER_EMAIL", "alice@example.com")
	var out, errw bytes.Buffer
	x := &cli{c: &client.Client{URL: srv.URL, HTTP: srv.Client()}, cwd: t.TempDir(), out: &out, errw: &errw, now: time.Now}
	for name, run := range map[string]func() error{
		"ask":      func() error { return x.ask([]string{"bob", "why?"}) },
		"reply":    func() error { return x.reply([]string{"3", "because"}) },
		"remember": func() error { return x.remember([]string{"use pgx"}) },
	} {
		err := run()
		if err == nil || !strings.Contains(err.Error(), "teamx "+name+" is off here") ||
			!strings.Contains(err.Error(), "TEAMX_PRIVATE is set") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if posts != 0 {
		t.Fatalf("%d writes reached the server from a private directory", posts)
	}
	if err := x.inbox(nil); err != nil {
		t.Fatalf("inbox must still read: %v", err)
	}
}
