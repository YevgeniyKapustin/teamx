package core

import (
	"context"
	"runtime"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PoolConfig parses a Postgres URL and fills in server-side defaults that the URL does not
// set itself (pool_max_conns=..., options=-c statement_timeout=... and so on keep priority):
//
//   - pool size: 2 connections per CPU, at least 8 and at most 64 (every request holds a
//     connection only for its own statements; the hook path is a few milliseconds);
//   - statement_timeout 10s: no request may hold a connection for long;
//   - idle_in_transaction_session_timeout 30s: a stuck transaction (for example a crashed
//     client of the same database) is ended, so it cannot hold row locks for long;
//   - lock_timeout 5s: a request waiting on a row lock fails instead of queueing forever;
//   - jit off: compiling a plan costs tens of milliseconds, more than any query here runs.
//
// Statements are prepared and cached per connection (pgx's default exec mode).
func PoolConfig(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(url, "pool_max_conns") {
		cfg.MaxConns = int32(min(max(2*runtime.NumCPU(), 8), 64))
	}
	if !strings.Contains(url, "pool_max_conn_idle_time") {
		cfg.MaxConnIdleTime = 5 * time.Minute
	}
	params := cfg.ConnConfig.RuntimeParams
	for k, v := range map[string]string{
		"statement_timeout":                   "10s",
		"idle_in_transaction_session_timeout": "30s",
		"lock_timeout":                        "5s",
		"jit":                                 "off",
	} {
		if _, ok := params[k]; !ok && !strings.Contains(params["options"], k) {
			params[k] = v
		}
	}
	return cfg, nil
}

// NewPool opens a pool with PoolConfig's defaults.
func NewPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := PoolConfig(url)
	if err != nil {
		return nil, err
	}
	return pgxpool.NewWithConfig(ctx, cfg)
}
