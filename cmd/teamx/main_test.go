package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthURL(t *testing.T) {
	t.Setenv("TEAMX_URL", "http://cfg:1")
	t.Setenv("TEAMX_ADDR", "0.0.0.0:8765")
	if u := healthURL(""); u != "http://127.0.0.1:8765" {
		t.Fatal(u)
	}
	if u := healthURL("http://x:2/"); u != "http://x:2" {
		t.Fatal(u)
	}
	t.Setenv("TEAMX_ADDR", "")
	if u := healthURL(""); u != "http://cfg:1" {
		t.Fatal(u)
	}
}

func TestHealthcheck(t *testing.T) {
	ok := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" || !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	if code := healthcheckCmd([]string{"--url", srv.URL}); code != 0 {
		t.Fatalf("healthy server: exit %d", code)
	}
	ok = false
	if code := healthcheckCmd([]string{"--url", srv.URL}); code != 1 {
		t.Fatalf("unhealthy server: exit %d", code)
	}
	if code := healthcheckCmd([]string{"--url", "http://127.0.0.1:1", "--timeout", "1s"}); code != 1 {
		t.Fatalf("server down: exit %d", code)
	}
}
