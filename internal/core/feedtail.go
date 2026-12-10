package core

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
)

// FeedTail returns the newest n events that Feed would also return, oldest first: newest in
// Feed's (transaction, id) order, so the id of the last one is a Feed cursor that skips none
// of them. A watcher starts from it and then continues with Feed from that id.
func (s *Service) FeedTail(ctx context.Context, repo string, n int) ([]FeedItem, error) {
	n = min(max(n, 1), 200)
	sql := `SELECT id, ts, user_name, user_key, repo, task, kind, text, session_id FROM events
		WHERE tx < pg_snapshot_xmin(pg_current_snapshot())`
	args := []any{n}
	if repo != "" {
		sql += " AND repo=$2"
		args = append(args, repo)
	}
	rows, err := s.pool.Query(ctx, sql+" ORDER BY tx DESC, id DESC LIMIT $1", args...)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (FeedItem, error) {
		var x FeedItem
		err := r.Scan(&x.ID, &x.TS, &x.User, &x.UserKey, &x.Repo, &x.Task, &x.Kind, &x.Text, &x.SessionID)
		return x, err
	})
	if items == nil {
		items = []FeedItem{}
	}
	slices.Reverse(items)
	return items, err
}
