package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/enyonee/teamx/internal/api"
	"github.com/enyonee/teamx/internal/client"
)

// searchCmd: teamx search [--repo R] [--limit N] <words...>
func searchCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	repo := fs.String("repo", "", "only this repository (default: all)")
	limit := fs.Int("limit", 0, "most results (default 8, at most 25)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	query := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(query) == "" {
		return errors.New("usage: teamx search [--repo R] [--limit N] <words>")
	}
	q := url.Values{"q": {query}}
	if *repo != "" {
		q.Set("repo", *repo)
	}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c := client.New()
	var out api.SearchResponse
	if err := c.Do(ctx, "GET", "/v1/search?"+q.Encode(), nil, &out); err != nil {
		return fmt.Errorf("search on %s: %w", c.URL, err)
	}
	fmt.Fprint(stdout, formatSearch(out))
	return nil
}

func formatSearch(r api.SearchResponse) string {
	if len(r.Hits) == 0 {
		return fmt.Sprintf("nothing found for %q\n", r.Query)
	}
	var b strings.Builder
	for _, h := range r.Hits {
		task := ""
		if h.Task != "" {
			task = " @ " + h.Task
		}
		fmt.Fprintf(&b, "[%s] %s, %s, %s%s\n    %s\n", h.Kind, h.User, h.When, h.Repo, task, h.Snippet)
	}
	return b.String()
}
