package main

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/enyonee/teamx/internal/spool"
)

func TestHealthURL(t *testing.T) {
	t.Setenv("TEAMX_URL", "http://cfg:1")
	t.Setenv("TEAMX_ADDR", "0.0.0.0:8765")
	if u, src := healthTarget(""); u != "http://127.0.0.1:8765" || src != "TEAMX_ADDR" {
		t.Fatal(u, src)
	}
	if u, src := healthTarget("http://x:2/"); u != "http://x:2" || src != "--url" {
		t.Fatal(u, src)
	}
	t.Setenv("TEAMX_ADDR", "")
	if u, src := healthTarget(""); u != "http://cfg:1" || src != "TEAMX_URL" {
		t.Fatal(u, src)
	}
	cfg := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("TEAMX_CONFIG", cfg)
	t.Setenv("TEAMX_URL", "")
	if _, src := healthTarget(""); !strings.HasPrefix(src, "default") {
		t.Fatal(src)
	}
	_ = os.WriteFile(cfg, []byte(`{"url":"http://team:8765"}`), 0o600)
	if u, src := healthTarget(""); u != "http://team:8765" || src != "config "+cfg {
		t.Fatal(u, src)
	}
}

func healthcheck(args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := healthcheckCmd(args, &o, &e)
	return code, o.String(), e.String()
}

func TestHealthcheck(t *testing.T) {
	status, body := http.StatusOK, `{"ok":true,"version":"v9.9.9"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	code, out, _ := healthcheck("--url", srv.URL)
	if code != 0 || !strings.HasPrefix(out, "ok: "+srv.URL+" answers, server v9.9.9") ||
		!strings.Contains(out, "latency") || !strings.Contains(out, "(URL from --url)") {
		t.Fatalf("healthy server: exit %d, %q", code, out)
	}
	body = `{"ok":true}`
	if _, out, _ := healthcheck("--url", srv.URL); !strings.Contains(out, "server unknown (server older than v0.1.1)") {
		t.Fatalf("old server: %q", out)
	}
	status, body = http.StatusServiceUnavailable, `{"error":"database unavailable"}`
	if code, out, errs := healthcheck("--url", srv.URL); code != 1 || out != "" ||
		!strings.Contains(errs, "HTTP 503: database unavailable") || !strings.Contains(errs, "Postgres") {
		t.Fatalf("unhealthy server: exit %d, %q %q", code, out, errs)
	}
	if code, _, errs := healthcheck("--url", "http://127.0.0.1:1", "--timeout", "1s"); code != 1 ||
		!strings.Contains(errs, "connection refused") || !strings.Contains(errs, "teamx serve") {
		t.Fatalf("server down: exit %d, %q", code, errs)
	}
}

func TestHealthcheckTimeout(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() // accepts into the backlog, never answers
	code, _, errs := healthcheck("--url", "http://"+l.Addr().String(), "--timeout", "300ms")
	if code != 1 || !strings.Contains(errs, "timeout: no answer within 300ms") {
		t.Fatalf("exit %d, %q", code, errs)
	}
}

func TestDiagnose(t *testing.T) {
	dns := &net.DNSError{Err: "no such host", Name: "teamx.corp", IsNotFound: true}
	what, hint := diagnose(dns, "http://teamx.corp:8765", time.Second)
	if !strings.Contains(what, `DNS: cannot resolve host "teamx.corp"`) || !strings.Contains(hint, "VPN") {
		t.Fatal(what, hint)
	}
	if _, hint := diagnose(dns, "http://teamx.example.com", time.Second); !strings.Contains(hint, "VPN") {
		t.Fatal(hint)
	}
	if _, hint := diagnose(errors.New("boom"), "http://10.1.2.3:8765", time.Second); !strings.Contains(hint, "VPN") {
		t.Fatal(hint)
	}
	if _, hint := diagnose(errors.New("boom"), "http://8.8.8.8:8765", time.Second); hint != "" {
		t.Fatal(hint)
	}
}

func TestInstallSummary(t *testing.T) {
	out := installSummary("install", "claude", "user", false, []string{"updated /h/.claude/settings.json"}, nil)
	if !strings.Contains(out, "  - updated /h/.claude/settings.json") || !strings.Contains(out, "restart running claude sessions") {
		t.Fatal(out)
	}
	out = installSummary("install", "codex", "user", false, []string{"check in Codex: /hooks should list the teamx hooks as trusted"}, nil)
	if !strings.Contains(out, "already installed") || !strings.Contains(out, "check in Codex") {
		t.Fatal(out)
	}
	if out := installSummary("uninstall", "hermes", "user", false, nil, nil); !strings.Contains(out, "not installed: nothing to remove") {
		t.Fatal(out)
	}
	if out := installSummary("install", "claude", "user", true, []string{"would update x"}, nil); !strings.Contains(out, "dry run") ||
		!strings.Contains(out, "without --dry-run") {
		t.Fatal(out)
	}
	if out := installSummary("install", "claude", "user", false, nil, errors.New("x")); !strings.Contains(out, "stopped on an error") {
		t.Fatal(out)
	}
}

func TestSpoolSummaryAndVersion(t *testing.T) {
	if s := spoolSummary(spool.Result{}, "/s", "http://x"); s != "spool: nothing queued in /s\n" {
		t.Fatal(s)
	}
	s := spoolSummary(spool.Result{Sent: 2, Dropped: 1, Kept: 3}, "/s", "http://x")
	if !strings.Contains(s, "sent 2 to http://x, dropped 1 (too old), left 3 in /s") || !strings.Contains(s, "healthcheck") {
		t.Fatal(s)
	}
	if v := versionLine(); !strings.HasPrefix(v, "teamx dev (go") {
		t.Fatal(v)
	}
}
