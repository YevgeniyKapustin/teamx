package spool

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/enyonee/teamx/internal/api"
	"github.com/enyonee/teamx/internal/client"
)

func TestFlush(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var got []string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev api.Event
		_ = json.NewDecoder(r.Body).Decode(&ev)
		mu.Lock()
		defer mu.Unlock()
		got = append(got, ev.EventID)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"context":""}`))
	}))
	defer srv.Close()
	c := &client.Client{URL: srv.URL, HTTP: srv.Client()}

	if _, err := Put(dir, &api.Event{Type: api.SessionEnd}); err == nil {
		t.Fatal("event without id accepted")
	}
	for _, id := range []string{"e1", "e2"} {
		if _, err := Put(dir, &api.Event{EventID: id, Type: api.SessionEnd, SessionID: "s"}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	_ = os.WriteFile(filepath.Join(dir, "0-broken.json"), []byte("nope"), 0o600)
	if !Pending(dir) {
		t.Fatal("nothing pending")
	}

	// server down: events stay
	down := &client.Client{URL: "http://127.0.0.1:1", HTTP: &http.Client{}}
	r, err := Flush(context.Background(), dir, down)
	if err != nil || r.Kept != 2 || r.Dropped != 1 || !Pending(dir) {
		t.Fatalf("down: %+v %v", r, err)
	}
	// 5xx: kept for later
	status = http.StatusServiceUnavailable
	if r, _ := Flush(context.Background(), dir, c); r.Kept != 2 {
		t.Fatalf("5xx: %+v", r)
	}
	status = http.StatusOK
	got = nil
	r, err = Flush(context.Background(), dir, c)
	if err != nil || r.Sent != 2 || Pending(dir) || len(got) != 2 || got[0] != "e1" || got[1] != "e2" {
		t.Fatalf("flush: %+v %v %v", r, err, got)
	}
	// 4xx cannot be fixed by a retry: dropped
	_, _ = Put(dir, &api.Event{EventID: "e3", Type: "bogus"})
	status = http.StatusBadRequest
	if r, _ := Flush(context.Background(), dir, c); r.Dropped != 1 || Pending(dir) {
		t.Fatalf("4xx: %+v", r)
	}
	// too old: dropped without sending
	p, _ := Put(dir, &api.Event{EventID: "e4", Type: api.SessionEnd})
	old := time.Now().Add(-MaxAge - time.Hour)
	_ = os.Chtimes(p, old, old)
	got = nil
	if r, _ := Flush(context.Background(), dir, c); r.Dropped != 1 || len(got) != 0 {
		t.Fatalf("old: %+v %v", r, got)
	}
	if r, err := Flush(context.Background(), filepath.Join(dir, "missing"), c); err != nil || r != (Result{}) {
		t.Fatalf("missing dir: %+v %v", r, err)
	}
}

func TestDir(t *testing.T) {
	t.Setenv("TEAMX_SPOOL", "/x/spool")
	if Dir() != "/x/spool" {
		t.Fatal(Dir())
	}
	t.Setenv("TEAMX_SPOOL", "")
	t.Setenv("XDG_STATE_HOME", "/state")
	if Dir() != filepath.Join("/state", "teamx", "spool") {
		t.Fatal(Dir())
	}
}

// A flusher that died while sending leaves a claimed file behind; the next flush returns it
// to the queue. A claim of a live flusher is left alone.
func TestFlushReclaimsOrphans(t *testing.T) {
	dir := t.TempDir()
	var got []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev api.Event
		_ = json.NewDecoder(r.Body).Decode(&ev)
		mu.Lock()
		got = append(got, ev.EventID)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"context":""}`))
	}))
	defer srv.Close()
	c := &client.Client{URL: srv.URL, HTTP: srv.Client()}
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Skip("no true binary")
	}
	for id, pid := range map[string]int{"orphan": dead.Process.Pid, "live": os.Getppid()} {
		p, err := Put(dir, &api.Event{EventID: id, Type: api.SessionEnd, SessionID: "s"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(p, filepath.Join(dir, "."+filepath.Base(p)+".sending-"+strconv.Itoa(pid))); err != nil {
			t.Fatal(err)
		}
	}
	if !Pending(dir) {
		t.Fatal("orphaned event not pending")
	}
	r, err := Flush(context.Background(), dir, c)
	if err != nil || r.Sent != 1 || len(got) != 1 || got[0] != "orphan" {
		t.Fatalf("flush: %+v %v %v", r, err, got)
	}
	if Pending(dir) {
		t.Fatal("a live flusher's claim counts as pending")
	}
}
