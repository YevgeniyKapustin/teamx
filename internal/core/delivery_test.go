package core_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/enyonee/teamx/internal/api"
	"github.com/enyonee/teamx/internal/core"
	"github.com/enyonee/teamx/internal/testpg"
)

// A touch tried live whose answer was lost goes to the spool with the same event id and
// source "spool": the redelivery replays the original instead of being refused (409).
func TestSpooledRedeliverySameEventID(t *testing.T) {
	s := newSvc(t, core.Config{})
	ev(t, s, api.SessionStart, "a1", alice, nil)
	e := api.Event{EventID: "touch-1", Type: api.Touch, SessionID: "a1", Actor: alice, Repo: repo, Task: "main",
		Paths: []string{"x.go"}}
	if _, err := s.HandleEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	e.Source = api.TouchSpooled
	r, err := s.HandleEvent(ctx, e)
	if err != nil || !r.Duplicate {
		t.Fatalf("redelivery from the spool: %+v %v", r, err)
	}
	// other content under the same id is still a conflict
	e.Paths = []string{"y.go"}
	if _, err := s.HandleEvent(ctx, e); status(err) != 409 {
		t.Fatalf("changed content: %v", err)
	}
}

// A live touch claimed an overlap but its answer was lost (the hook timed out and spooled the
// touch): the redelivery from the spool releases the claim, so the next prompt shows it, once.
func TestLostTouchAnswerOverlapOnNextPrompt(t *testing.T) {
	s := newSvc(t, core.Config{})
	ev(t, s, api.SessionStart, "a1", alice, nil)
	ev(t, s, api.SessionStart, "b1", bob, nil)
	touch(t, s, "a1", alice, "main", "x.go")
	e := api.Event{EventID: "lost-1", Type: api.Touch, SessionID: "b1", Actor: bob, Repo: repo, Task: "main",
		Paths: []string{"x.go"}}
	r, err := s.HandleEvent(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	has(t, "live touch", r.Context, "Alice", "x.go") // the answer that never reached the session
	e.Source = api.TouchSpooled
	if r, err = s.HandleEvent(ctx, e); err != nil || !r.Duplicate || r.Context != "" || r.Notice != "" {
		t.Fatalf("redelivery from the spool: %+v %v", r, err)
	}
	r = ev(t, s, api.Prompt, "b1", bob, func(e *api.Event) { e.Text = "go on" })
	has(t, "next prompt", r.Context, "Overlaps with teammates' live sessions", "Alice", "x.go")
	has(t, "notice", r.Notice, "teamx: overlap: Alice")
	if r = ev(t, s, api.Prompt, "b1", bob, func(e *api.Event) { e.Text = "more" }); strings.Contains(r.Notice+r.Context, "overlap") {
		t.Fatalf("overlap repeated: %+v", r)
	}
	// a retry of the live touch (same id, no source) still replays its answer
	e.Source = ""
	if r, err = s.HandleEvent(ctx, e); err != nil || !r.Duplicate || !strings.Contains(r.Context, "Alice") {
		t.Fatalf("live retry: %+v %v", r, err)
	}
}

// A hook that cannot show the answer (Hermes post_tool_call) sends the touch as observed: the
// overlap is not claimed in the lost answer but reaches the session on its next prompt.
func TestObservedTouchOverlapOnNextPrompt(t *testing.T) {
	s := newSvc(t, core.Config{})
	ev(t, s, api.SessionStart, "a1", alice, nil)
	ev(t, s, api.SessionStart, "b1", bob, nil)
	touch(t, s, "a1", alice, "main", "x.go")
	r := ev(t, s, api.Touch, "b1", bob, func(e *api.Event) { e.Paths, e.Source = []string{"x.go"}, api.TouchObserved })
	if r.Context != "" || r.Notice != "" {
		t.Fatalf("observed touch answered: %+v", r)
	}
	r = ev(t, s, api.Prompt, "b1", bob, func(e *api.Event) { e.Text = "go on" })
	has(t, "next prompt", r.Context, "Overlaps with teammates' live sessions", "Alice", "x.go")
	has(t, "notice", r.Notice, "teamx: overlap: Alice")
}

// A spooled touch of a sibling repository (the session works in repo, edits other) reaches
// the session on its next prompt, with the file named by its repository.
func TestSpooledSiblingRepoOverlapOnNextPrompt(t *testing.T) {
	const other = "github.com/acme/lib"
	s := newSvc(t, core.Config{})
	ev(t, s, api.SessionStart, "a1", alice, func(e *api.Event) { e.Repo = other })
	ev(t, s, api.SessionStart, "b1", bob, nil)
	ev(t, s, api.Touch, "a1", alice, func(e *api.Event) { e.Repo, e.Paths = other, []string{"pkg/y.go"} })
	r := ev(t, s, api.Touch, "b1", bob, func(e *api.Event) {
		e.Repo, e.Paths, e.Source = other, []string{"pkg/y.go"}, api.TouchSpooled
	})
	if r.Context != "" {
		t.Fatalf("spooled touch answered: %+v", r)
	}
	r = ev(t, s, api.Prompt, "b1", bob, func(e *api.Event) { e.Text = "go on" })
	has(t, "next prompt", r.Context, "Alice", other+":pkg/y.go")
}

// A touch delivered after session_end (from the spool) leaves the session closed, keeps its
// heartbeat, and adds the file to the handoff; files of another repository carry its name.
func TestLateTouchAfterSessionEnd(t *testing.T) {
	pool := testpg.Pool(t)
	s := core.New(pool, core.Config{})
	task := func(e *api.Event) { e.Task = "LFS-9" }
	ev(t, s, api.SessionStart, "a1", alice, task)
	ev(t, s, api.Prompt, "a1", alice, func(e *api.Event) { e.Task, e.Text = "LFS-9", "Fix the exporter" })
	ev(t, s, api.Touch, "a1", alice, func(e *api.Event) { e.Task, e.Paths = "LFS-9", []string{"a.go"} })
	ev(t, s, api.SessionEnd, "a1", alice, task)
	var hb0 time.Time
	if err := pool.QueryRow(ctx, "SELECT heartbeat_at FROM sessions WHERE id='a1'").Scan(&hb0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	ev(t, s, api.Touch, "a1", alice, func(e *api.Event) {
		e.Task, e.Paths, e.Source = "LFS-9", []string{"b.go"}, api.TouchSpooled
	})
	ev(t, s, api.Touch, "a1", alice, func(e *api.Event) {
		e.Task, e.Repo, e.Paths, e.Source = "LFS-9", "github.com/acme/lib", []string{"c.go"}, api.TouchSpooled
	})
	var st string
	var hb time.Time
	if err := pool.QueryRow(ctx, "SELECT status, heartbeat_at FROM sessions WHERE id='a1'").Scan(&st, &hb); err != nil {
		t.Fatal(err)
	}
	if st != "ended" || !hb.Equal(hb0) {
		t.Fatalf("late touch revived the session: %s %v -> %v", st, hb0, hb)
	}
	h, err := s.Handoffs(ctx, repo, "LFS-9")
	if err != nil || len(h.Handoffs) != 1 {
		t.Fatalf("%+v %v", h, err)
	}
	files := h.Handoffs[0].Files
	for _, want := range []string{"a.go", "b.go", "github.com/acme/lib:c.go"} {
		if !slices.Contains(files, want) {
			t.Fatalf("handoff files %v lack %q", files, want)
		}
	}
}

// Sweep deletes handoffs older than HandoffRetention and keeps newer ones.
func TestSweepDeletesOldHandoffs(t *testing.T) {
	pool := testpg.Pool(t)
	s := core.New(pool, core.Config{HandoffRetention: 10 * 24 * time.Hour})
	for _, sid := range []string{"old", "new"} {
		task := func(e *api.Event) { e.Task = "LFS-" + sid }
		ev(t, s, api.SessionStart, sid, alice, task)
		ev(t, s, api.Prompt, sid, alice, func(e *api.Event) { e.Task, e.Text = "LFS-"+sid, "work" })
		ev(t, s, api.SessionEnd, sid, alice, task)
	}
	if _, err := pool.Exec(ctx, "UPDATE handoffs SET ended_at=now()-interval '11 days' WHERE session_id='old'"); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	var left []string
	rows, _ := pool.Query(ctx, "SELECT session_id FROM handoffs ORDER BY 1")
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		left = append(left, id)
	}
	if strings.Join(left, ",") != "new" {
		t.Fatalf("handoffs after sweep: %v", left)
	}
}

// FeedTail takes the newest events in Feed's (transaction, id) order: an event committed by a
// newer transaction with a smaller id is newer than one with a larger id from an older one.
func TestFeedTailTransactionOrder(t *testing.T) {
	pool := testpg.Pool(t)
	s := core.New(pool, core.Config{})
	older, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer older.Rollback(ctx)
	if _, err := older.Exec(ctx, "SELECT pg_current_xact_id()"); err != nil { // takes the older xid
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO events(repo,kind,text) VALUES ($1,'turn','newer tx, smaller id')", repo); err != nil {
		t.Fatal(err)
	}
	if _, err := older.Exec(ctx, "INSERT INTO events(repo,kind,text) VALUES ($1,'turn','older tx, larger id')", repo); err != nil {
		t.Fatal(err)
	}
	if err := older.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	feedUntil(t, s, repo, func(f []core.FeedItem) bool { return len(f) == 2 })
	tail, err := s.FeedTail(ctx, repo, 1)
	if err != nil || len(tail) != 1 || tail[0].Text != "newer tx, smaller id" {
		t.Fatalf("tail: %+v %v", tail, err)
	}
}
