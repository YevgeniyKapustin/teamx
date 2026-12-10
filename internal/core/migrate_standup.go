package core

// Migration 5 serves GET /v1/standup: it reads knowledge and questions by time. It lives in its
// own file and is appended from init so that it does not collide with other migrations.
func init() {
	migrations = append(migrations, struct {
		version int
		name    string
		sql     string
	}{5, "standup indexes", `
CREATE INDEX knowledge_ts ON knowledge(ts);
CREATE INDEX inbox_ts ON inbox(ts);
CREATE INDEX inbox_answered_at ON inbox(answered_at) WHERE answered_at IS NOT NULL;
`})
}
