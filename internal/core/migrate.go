package core

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Each migration runs once, in order, inside one transaction, under an advisory lock.
// Append new migrations; never edit an applied one.
var migrations = []struct {
	version int
	name    string
	sql     string
}{
	{1, "initial schema", `
CREATE TABLE people(
  user_key    text PRIMARY KEY,
  name        text NOT NULL DEFAULT '',
  email       text NOT NULL DEFAULT '',
  host        text NOT NULL DEFAULT '',
  agent       text NOT NULL DEFAULT '',
  first_seen  timestamptz NOT NULL DEFAULT now(),
  last_seen   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions(
  id            text PRIMARY KEY,
  user_key      text NOT NULL,
  user_name     text NOT NULL DEFAULT '',
  agent         text NOT NULL DEFAULT '',
  host          text NOT NULL DEFAULT '',
  repo          text NOT NULL DEFAULT '',
  task          text NOT NULL DEFAULT '',
  cwd           text NOT NULL DEFAULT '',
  goal          text NOT NULL DEFAULT '',
  plan          text NOT NULL DEFAULT '',
  progress      text NOT NULL DEFAULT '',
  status        text NOT NULL DEFAULT 'active',
  started_at    timestamptz NOT NULL DEFAULT now(),
  heartbeat_at  timestamptz NOT NULL DEFAULT now(),
  ended_at      timestamptz,
  event_cursor  bigint NOT NULL DEFAULT 0,
  turns         integer NOT NULL DEFAULT 0
);
CREATE INDEX sessions_repo_hb ON sessions(repo, heartbeat_at DESC);
CREATE INDEX sessions_user_hb ON sessions(user_key, heartbeat_at DESC);

CREATE TABLE events(
  id          bigserial PRIMARY KEY,
  ts          timestamptz NOT NULL DEFAULT now(),
  session_id  text NOT NULL DEFAULT '',
  user_key    text NOT NULL DEFAULT '',
  user_name   text NOT NULL DEFAULT '',
  repo        text NOT NULL DEFAULT '',
  task        text NOT NULL DEFAULT '',
  kind        text NOT NULL,
  text        text NOT NULL DEFAULT '',
  meta        jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX events_repo_id ON events(repo, id);
CREATE INDEX events_session ON events(session_id, id);

-- client event ids: a retried event replays the stored response
CREATE TABLE client_events(
  event_id    text PRIMARY KEY,
  req_hash    text NOT NULL,
  response    jsonb,
  ts          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX client_events_ts ON client_events(ts);

CREATE TABLE knowledge(
  id          bigserial PRIMARY KEY,
  ts          timestamptz NOT NULL DEFAULT now(),
  user_key    text NOT NULL,
  user_name   text NOT NULL DEFAULT '',
  repo        text NOT NULL DEFAULT '',
  task        text NOT NULL DEFAULT '',
  session_id  text NOT NULL DEFAULT '',
  kind        text NOT NULL DEFAULT 'decision',
  text        text NOT NULL,
  UNIQUE(user_key, repo, text)
);

-- status: pending -> delivered -> answered | expired (an expired question may still be answered)
CREATE TABLE inbox(
  id             bigserial PRIMARY KEY,
  ts             timestamptz NOT NULL DEFAULT now(),
  from_user      text NOT NULL,
  from_name      text NOT NULL DEFAULT '',
  to_user        text NOT NULL,
  to_name        text NOT NULL DEFAULT '',
  repo           text NOT NULL DEFAULT '',
  question       text NOT NULL,
  question_hash  text NOT NULL,
  auto_answer    text NOT NULL DEFAULT '',
  auto_sources   jsonb NOT NULL DEFAULT '[]'::jsonb,
  status         text NOT NULL DEFAULT 'pending',
  delivered_at   timestamptz,
  answer         text,
  answered_at    timestamptz,
  expires_at     timestamptz NOT NULL,
  outcome_seen   boolean NOT NULL DEFAULT false,
  hops           integer NOT NULL DEFAULT 0,
  parent_id      bigint REFERENCES inbox(id)
);
CREATE INDEX inbox_to ON inbox(to_user, status);
CREATE INDEX inbox_from ON inbox(from_user, status);
CREATE INDEX inbox_open_hash ON inbox(from_user, to_user, question_hash) WHERE status IN ('pending','delivered');

CREATE TABLE transcripts(
  session_id  text PRIMARY KEY,
  user_key    text NOT NULL,
  repo        text NOT NULL DEFAULT '',
  text        text NOT NULL,
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE docs(
  id          bigserial PRIMARY KEY,
  ts          timestamptz NOT NULL DEFAULT now(),
  user_key    text NOT NULL,
  repo        text NOT NULL DEFAULT '',
  source      text NOT NULL,
  ref         text NOT NULL DEFAULT '',
  text        text NOT NULL,
  tsv         tsvector GENERATED ALWAYS AS (to_tsvector('simple', text)) STORED
);
CREATE INDEX docs_tsv ON docs USING gin(tsv);
CREATE INDEX docs_user_repo ON docs(user_key, repo);
CREATE INDEX docs_source_ref ON docs(source, ref);
`},
	{2, "concurrent writers: transaction-ordered cursors; indexes for the hot paths", `
-- Writers no longer share one lock, so ids are not committed in id order. Every event records
-- its transaction id. A session cursor is (cursor_tx, event_cursor) plus seen_tx: every
-- transaction older than cursor_tx is final (it was older than every transaction running at
-- the time, pg_snapshot_xmin), and seen_tx lists newer transactions already delivered.
-- Existing rows get tx = 1: for them the order stays the id order of the old serialised writes.
ALTER TABLE events ADD COLUMN tx xid8 NOT NULL DEFAULT '1';
ALTER TABLE events ALTER COLUMN tx SET DEFAULT pg_current_xact_id();
ALTER TABLE sessions ADD COLUMN cursor_tx xid8 NOT NULL DEFAULT '1';
ALTER TABLE sessions ADD COLUMN seen_tx xid8[] NOT NULL DEFAULT '{}';

-- feed and per-turn updates: (repo, tx, id) range scans; the feed without a repository
DROP INDEX events_repo_id;
CREATE INDEX events_repo_tx ON events(repo, tx, id);
CREATE INDEX events_tx ON events(tx, id);
-- digest: the latest subagent results of a session
CREATE INDEX events_session_subagent ON events(session_id, id) WHERE kind = 'subagent';

-- one decision per repository: norm_key is the normalised text (core.norm), so a decision
-- quoted by a teammate's session is recognised as the existing one and keeps its author
ALTER TABLE knowledge ADD COLUMN norm_key text NOT NULL DEFAULT '';
UPDATE knowledge SET norm_key = regexp_replace(
  lower(regexp_replace(regexp_replace(text, '[' || chr(96) || '*_«»"'']', '', 'g'), '^\s+|\s+$', '', 'g')),
  '^(decision|решение)\s*:\s*', '');
CREATE INDEX knowledge_repo_norm ON knowledge(repo, norm_key);

-- digest: latest decisions of a repository; ask: latest decisions of a person
CREATE INDEX knowledge_repo_id ON knowledge(repo, id);
CREATE INDEX knowledge_user_id ON knowledge(user_key, id);

-- team view without a repository; the idle-session sweep
CREATE INDEX sessions_hb ON sessions(heartbeat_at);
CREATE INDEX sessions_active_hb ON sessions(heartbeat_at) WHERE status = 'active';

-- inbox listings (latest first) and the per-turn claim of open questions and unseen outcomes
DROP INDEX inbox_to;
DROP INDEX inbox_from;
CREATE INDEX inbox_to_id ON inbox(to_user, id);
CREATE INDEX inbox_from_id ON inbox(from_user, id);
CREATE INDEX inbox_open_to ON inbox(to_user) WHERE status IN ('pending','delivered');
CREATE INDEX inbox_open_from ON inbox(from_user) WHERE status IN ('pending','delivered');
CREATE INDEX inbox_unseen ON inbox(from_user) WHERE NOT outcome_seen AND status IN ('answered','expired');
CREATE INDEX inbox_open_expiry ON inbox(expires_at) WHERE status IN ('pending','delivered');
`},
	{3, "work overlaps (touched files) and task handoffs", `
-- files a session changed, relative to the repository root; one row per (session, file)
CREATE TABLE touches(
  session_id  text NOT NULL,
  user_key    text NOT NULL,
  repo        text NOT NULL DEFAULT '',
  path        text NOT NULL,
  first_at    timestamptz NOT NULL DEFAULT now(),
  touched_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (session_id, repo, path)
);
-- "who else touched this file in this repository in the last N hours"
CREATE INDEX touches_repo_path_ts ON touches(repo, path, touched_at DESC);
-- the purge of old touches
CREATE INDEX touches_ts ON touches(touched_at);

-- "who else works on the same task in this repository right now"
CREATE INDEX sessions_repo_task_active ON sessions(repo, task, heartbeat_at) WHERE status = 'active';

-- overlaps already shown to a session (path '' = the same task): each is shown once
CREATE TABLE overlap_seen(
  session_id        text NOT NULL,
  other_session_id  text NOT NULL,
  path              text NOT NULL,
  ts                timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (session_id, other_session_id, path)
);
CREATE INDEX overlap_seen_ts ON overlap_seen(ts);

-- what a closed session leaves for the next session on the same task; claimed_by is the
-- first new session that received it in its digest
CREATE TABLE handoffs(
  session_id  text PRIMARY KEY,
  user_key    text NOT NULL,
  user_name   text NOT NULL DEFAULT '',
  agent       text NOT NULL DEFAULT '',
  repo        text NOT NULL DEFAULT '',
  task        text NOT NULL,
  goal        text NOT NULL DEFAULT '',
  result      text NOT NULL DEFAULT '',
  plan        text NOT NULL DEFAULT '',
  decisions   text[] NOT NULL DEFAULT '{}',
  files       text[] NOT NULL DEFAULT '{}',
  ended_at    timestamptz NOT NULL DEFAULT now(),
  claimed_by  text,
  claimed_at  timestamptz
);
CREATE INDEX handoffs_repo_task ON handoffs(repo, task, ended_at DESC);
-- a handoff lists the decisions its session recorded
CREATE INDEX knowledge_session ON knowledge(session_id, id) WHERE session_id <> '';
`},
	{4, "search over team knowledge: tsvector columns and GIN indexes on decisions and session cards", `
-- team_search: decisions/findings (knowledge.text) and session summaries (goal, plan, latest
-- result) across all repositories. 'simple' configuration: texts are Russian and English, so
-- no stemming; partial words are matched by prefix queries (word:*) instead of pg_trgm, which
-- needs a CREATE EXTENSION privilege and a shared schema.
ALTER TABLE knowledge ADD COLUMN tsv tsvector GENERATED ALWAYS AS (to_tsvector('simple', text)) STORED;
CREATE INDEX knowledge_tsv ON knowledge USING gin(tsv);
ALTER TABLE sessions ADD COLUMN tsv tsvector GENERATED ALWAYS AS
  (to_tsvector('simple', goal || ' ' || plan || ' ' || progress)) STORED;
CREATE INDEX sessions_tsv ON sessions USING gin(tsv);
`},
	{5, "standup indexes", `
-- GET /v1/standup reads decisions and questions by time
CREATE INDEX knowledge_ts ON knowledge(ts);
CREATE INDEX inbox_ts ON inbox(ts);
CREATE INDEX inbox_answered_at ON inbox(answered_at) WHERE answered_at IS NOT NULL;
`},
	{6, "overlap_seen.event_id: the touch whose answer claimed an overlap", `
-- a live touch whose answer was lost is redelivered from the spool under the same event id:
-- the overlaps that answer claimed are released so the session sees them on its next prompt
ALTER TABLE overlap_seen ADD COLUMN event_id text NOT NULL DEFAULT '';
CREATE INDEX overlap_seen_event ON overlap_seen(session_id, event_id) WHERE event_id <> '';
`},
}

const migrateLockKey = 0x7465616d78310001 // "teamx1"

// Migrate applies pending migrations and returns the versions applied.
func Migrate(ctx context.Context, pool *pgxpool.Pool) ([]int, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(migrateLockKey)); err != nil {
		return nil, err
	}
	defer conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", int64(migrateLockKey)) //nolint:errcheck
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations(
		version integer PRIMARY KEY, name text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return nil, err
	}
	rows, err := conn.Query(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	done, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	for _, v := range done {
		seen[v] = true
	}
	var applied []int
	for _, m := range migrations {
		if seen[m.version] {
			continue
		}
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, m.sql); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO schema_migrations(version, name) VALUES ($1, $2)", m.version, m.name)
			return err
		})
		if err != nil {
			return applied, fmt.Errorf("migration %d (%s): %w", m.version, m.name, err)
		}
		applied = append(applied, m.version)
	}
	return applied, nil
}
