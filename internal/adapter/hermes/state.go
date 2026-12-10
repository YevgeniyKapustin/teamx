package hermes

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, read-only use
)

// state reads Hermes' session store ($HERMES_HOME/state.db) read-only. Every method degrades
// to empty results: a hook never fails because the store is missing, locked or of another
// schema version.
type state struct{ db *sql.DB }

func openState() *state {
	p := filepath.Join(hermesHome(), "state.db")
	if _, err := os.Stat(p); err != nil {
		return &state{}
	}
	u := url.URL{Scheme: "file", Path: uriPath(p), RawQuery: "mode=ro&_pragma=busy_timeout(2000)&_pragma=query_only(1)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return &state{}
	}
	db.SetMaxOpenConns(1)
	return &state{db: db}
}

// uriPath is the path part of an SQLite file: URI: "/" separators and a leading "/" (on
// Windows C:\x\state.db becomes /C:/x/state.db, as SQLite expects).
func uriPath(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

func (s *state) close() {
	if s.db != nil {
		_ = s.db.Close()
	}
}

type sessionInfo struct{ Cwd, Parent string }

func (s *state) session(id string) sessionInfo {
	var info sessionInfo
	if s.db == nil {
		return info
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(cwd,''), COALESCE(parent_session_id,'') FROM sessions WHERE id=?`, id).
		Scan(&info.Cwd, &info.Parent)
	return info
}

// excerpt returns the session's latest user and assistant messages as a transcript excerpt.
func (s *state) excerpt(id string) string {
	if s.db == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	const q = `SELECT role, COALESCE(content,'') FROM messages WHERE session_id=? AND role IN ('user','assistant')`
	rows, err := s.db.QueryContext(ctx, q+` AND active=1 ORDER BY id DESC LIMIT 400`, id)
	if err != nil { // older or newer schema without the active flag
		rows, err = s.db.QueryContext(ctx, q+` ORDER BY id DESC LIMIT 400`, id)
	}
	if err != nil {
		return ""
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var role, content string
		if rows.Scan(&role, &content) != nil {
			continue
		}
		if l := transcriptLine(role, content); l != "" {
			lines = append(lines, l)
		}
	}
	slices.Reverse(lines)
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return cut(out)
}
