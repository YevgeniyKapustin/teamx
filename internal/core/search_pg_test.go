package core_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/enyonee/teamx/internal/api"
	"github.com/enyonee/teamx/internal/core"
)

func TestSearchKnowledgeAndSessions(t *testing.T) {
	s := newSvc(t, core.Config{})
	other := "github.com/acme/billing"
	if _, err := s.Remember(ctx, api.RememberRequest{Actor: alice, Repo: repo, Kind: "decision",
		Text: "Use pgx v5 for the store layer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Remember(ctx, api.RememberRequest{Actor: bob, Repo: other, Kind: "lesson",
		Text: "Миграции базы данных запускаем только через CI, никогда руками"}); err != nil {
		t.Fatal(err)
	}
	ev(t, s, api.SessionStart, "a1", alice, nil)
	ev(t, s, api.Prompt, "a1", alice, func(e *api.Event) {
		e.Text = "Refactor the invoice exporter\nPlan:\n1. csv writer\n2. retries"
	})
	ev(t, s, api.TurnEnd, "a1", alice, func(e *api.Event) { e.Text = "Exporter now streams rows to the csv writer." })

	search := func(q, r string) []api.SearchHit {
		t.Helper()
		out, err := s.Search(ctx, q, r, 0)
		if err != nil {
			t.Fatal(err)
		}
		return out.Hits
	}

	// across all repositories, by decision text
	h := search("pgx", "")
	if len(h) != 1 || h[0].Kind != "decision" || h[0].User != "Alice" || h[0].Repo != repo || !strings.Contains(h[0].Snippet, "«pgx»") {
		t.Fatalf("pgx: %+v", h)
	}
	// Russian, other repository, by a word form that differs ("миграции" vs "миграциям")
	h = search("миграциям базы", "")
	if len(h) != 1 || h[0].Kind != "lesson" || h[0].Repo != other || h[0].User != "Bob" {
		t.Fatalf("russian: %+v", h)
	}
	// a partial word, in a session summary (goal, plan, latest result)
	h = search("export csv", "")
	if len(h) != 1 || h[0].Kind != "session" || h[0].User != "Alice" || h[0].Task != "main" {
		t.Fatalf("session: %+v", h)
	}
	if h = search("stream", ""); len(h) != 1 || h[0].Kind != "session" {
		t.Fatalf("prefix: %+v", h)
	}
	// repository filter
	if h = search("pgx", other); len(h) != 0 {
		t.Fatalf("filter: %+v", h)
	}
	if h = search("pgx", repo); len(h) != 1 {
		t.Fatalf("filter own: %+v", h)
	}
	// every word must match; when none does, any word does
	h = search("pgx exporter", "")
	if len(h) != 2 {
		t.Fatalf("or fallback: %+v", h)
	}
	if h = search("nonexistentword", ""); len(h) != 0 {
		t.Fatalf("none: %+v", h)
	}
	// hostile query text is only words
	if _, err := s.Search(ctx, "'); DROP TABLE knowledge; --", "", 0); err != nil {
		t.Fatal(err)
	}
	if h = search("pgx", ""); len(h) != 1 {
		t.Fatal("table damaged")
	}
	if _, err := s.Search(ctx, " ! ", "", 0); core.StatusOf(err) != http.StatusBadRequest {
		t.Fatalf("empty query: %v", err)
	}
}

func TestSearchRanksFreshAndLimit(t *testing.T) {
	s := newSvc(t, core.Config{})
	for i := 0; i < 30; i++ {
		if _, err := s.Remember(ctx, api.RememberRequest{Actor: alice, Repo: repo,
			Text: "cache layer note number " + strings.Repeat("x", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := s.Search(ctx, "cache", "", 5)
	if err != nil || len(out.Hits) != 5 {
		t.Fatalf("limit: %v %d", err, len(out.Hits))
	}
	out, _ = s.Search(ctx, "cache", "", 1000)
	if len(out.Hits) != 25 {
		t.Fatalf("max limit: %d", len(out.Hits))
	}
}
