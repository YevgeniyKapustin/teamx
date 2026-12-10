// Command teamx-bench seeds a Postgres schema with synthetic team history and measures the
// teamx HTTP API under concurrent sessions: per-request latency (p50/p95/p99) and throughput.
//
// The server runs in-process on a loopback listener against the real Postgres, so the
// numbers include JSON, HTTP and every database round trip. Usage:
//
//	teamx-bench -db postgres://... -schema bench -seed
//	teamx-bench -db postgres://... -schema bench -sessions 50 -duration 30s -rate 10
//
// -db is required and never read from TEAMX_DATABASE_URL: -seed drops the schema. Use a
// scratch database.
//
// -explain logs the plan of every statement (auto_explain, superuser only) to the server log
// while one request of each kind runs; read it from the Postgres log afterwards.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/enyonee/teamx/internal/api"
	"github.com/enyonee/teamx/internal/core"
	"github.com/enyonee/teamx/internal/server"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	dbURL := flag.String("db", "", "Postgres URL (required; never taken from the environment)")
	schema := flag.String("schema", "bench", "schema to use (created when missing)")
	seed := flag.Bool("seed", false, "drop and re-create the schema with synthetic data")
	events := flag.Int("events", 100_000, "seeded events")
	decisions := flag.Int("decisions", 10_000, "seeded decisions")
	sessions := flag.Int("seed-sessions", 1_000, "seeded sessions")
	repos := flag.Int("repos", 20, "seeded repositories")
	users := flag.Int("users", 100, "seeded people")
	workers := flag.Int("sessions", 50, "concurrent hook sessions in the load phase")
	readers := flag.Int("readers", 4, "concurrent readers (now, feed, ask, reply) in the load phase")
	rate := flag.Float64("rate", 0, "requests per second per session and per reader; 0 = as fast as possible")
	duration := flag.Duration("duration", 20*time.Second, "load phase length (0 = skip)")
	single := flag.Int("single", 200, "requests per kind in the single-client phase (0 = skip)")
	poolSize := flag.Int("pool", 0, "max pool connections (0 = core default)")
	explain := flag.Bool("explain", false, "log plans of one request of each kind via auto_explain")
	out := flag.String("out", "", "also write the report as JSON to this file")
	cpuprofile := flag.String("cpuprofile", "", "write a CPU profile of the run (client and server) to this file")
	flag.Parse()
	if *dbURL == "" {
		// TEAMX_DATABASE_URL usually names the team's server, and -seed drops a schema there
		log.Fatal("-db is required: point it at a scratch database (-seed drops and re-creates the schema)")
	}
	ctx := context.Background()

	admin, err := pgx.Connect(ctx, *dbURL)
	if err != nil {
		log.Fatal(err)
	}
	if *seed {
		if _, err := admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+*schema+" CASCADE"); err != nil {
			log.Fatal(err)
		}
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+*schema); err != nil {
		log.Fatal(err)
	}
	admin.Close(ctx)

	cfg, err := core.PoolConfig(*dbURL)
	if err != nil {
		log.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = *schema
	if *poolSize > 0 {
		cfg.MaxConns = int32(*poolSize)
	}
	if *explain {
		cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
			_, err := c.Exec(ctx, `LOAD 'auto_explain'; SET auto_explain.log_min_duration=0;
				SET auto_explain.log_analyze=on; SET auto_explain.log_buffers=on; SET auto_explain.log_timing=on;
				SET auto_explain.log_nested_statements=on`)
			return err
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	if _, err := core.Migrate(ctx, pool); err != nil {
		log.Fatal(err)
	}
	if *seed {
		t0 := time.Now()
		if err := seedData(ctx, pool, *events, *decisions, *sessions, *repos, *users); err != nil {
			log.Fatal(err)
		}
		log.Printf("seeded in %s", time.Since(t0).Round(time.Millisecond))
	}

	// a server in steady state has its connections open: open them all before measuring
	var conns []*pgxpool.Conn
	for range pool.Config().MaxConns {
		c, err := pool.Acquire(ctx)
		if err != nil {
			log.Fatal(err)
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		c.Release()
	}
	svc := core.New(pool, core.Config{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Handler: server.Handler(svc, pool.Ping, slog.New(slog.NewTextHandler(io.Discard, nil)))}
	go srv.Serve(ln) //nolint:errcheck
	defer srv.Close()
	b := &bench{base: "http://" + ln.Addr().String(), repos: *repos, users: *users,
		hc:  &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 512, MaxConnsPerHost: 512}},
		lat: map[string][]time.Duration{}}

	if *cpuprofile != "" {
		f, err := os.Create(*cpuprofile)
		if err != nil {
			log.Fatal(err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			log.Fatal(err)
		}
		defer pprof.StopCPUProfile()
	}
	report := map[string]any{"pool_max_conns": pool.Config().MaxConns, "sessions": *workers, "readers": *readers,
		"rate_per_session": *rate}
	if *explain {
		b.explainPass()
		log.Print("explain pass done; plans are in the Postgres server log")
		return
	}
	if *single > 0 {
		b.singlePhase(*single)
		report["single"] = b.summary(0)
		b.lat = map[string][]time.Duration{}
	}
	if *duration > 0 {
		el := b.loadPhase(*workers, *readers, *rate, *duration)
		report["load"] = b.summary(el)
		report["load_seconds"] = el.Seconds()
	}
	js, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(js))
	if *out != "" {
		if err := os.WriteFile(*out, append(js, '\n'), 0o644); err != nil {
			log.Fatal(err)
		}
	}
}

var vocab = strings.Fields(`postgres index cursor session digest inbox question answer search vector
	migration schema pool latency queue worker deploy release branch merge review test race lock
	transaction commit rollback retry timeout cache memory cpu disk network proxy router handler
	server client adapter hook event feed knowledge decision finding lesson plan goal progress
	result summary transcript chunk token budget model agent prompt context team people repo
	task status active ended expired delivered pending answered owner reviewer config secret
	metric alert dashboard trace span log level error panic recover signal shutdown startup
	build image container volume network ingress service endpoint health probe ready live`)

// seedData fills the schema with history shaped like a busy team: sessions spread over two
// days, events, decisions with their search documents, turn summaries, transcripts, questions.
func seedData(ctx context.Context, pool *pgxpool.Pool, events, decisions, sessions, repos, users int) error {
	words := "ARRAY['" + strings.Join(vocab, "','") + "']"
	// rtext(n, salt): n random words; salt references the outer row so it is evaluated per row
	rtext := func(n int, salt string) string {
		return fmt.Sprintf(`(SELECT string_agg((%s)[1+floor(random()*%d)::int], ' ') FROM generate_series(1,%d) WHERE %s IS NOT NULL)`,
			words, len(vocab), n, salt)
	}
	stmts := []string{
		fmt.Sprintf(`INSERT INTO people(user_key,name,email,host,agent,last_seen)
			SELECT 'u'||i||'@example.test', 'User '||i, 'u'||i||'@example.test', 'host'||i, 'claude',
			now() - (i %% 600) * interval '1 minute' FROM generate_series(0,%d) i`, users-1),
		fmt.Sprintf(`INSERT INTO sessions(id,user_key,user_name,agent,host,repo,task,goal,plan,progress,status,
			started_at,heartbeat_at,ended_at,turns)
			SELECT 'seed-'||i, 'u'||(i%%%[2]d)||'@example.test', 'User '||(i%%%[2]d), 'claude', 'host',
			'repo'||(i%%%[3]d), 'task'||(i%%7), %[4]s, %[5]s, %[6]s,
			CASE WHEN i%%3=0 THEN 'active' ELSE 'ended' END,
			now() - (i %% 2880) * interval '1 minute' - interval '1 hour', now() - (i %% 2880) * interval '1 minute',
			CASE WHEN i%%3=0 THEN NULL ELSE now() - (i %% 2880) * interval '1 minute' END, i %% 40
			FROM generate_series(0,%[1]d) i`, sessions-1, users, repos, rtext(12, "i"), rtext(20, "i"), rtext(40, "i")),
		fmt.Sprintf(`INSERT INTO events(ts,session_id,user_key,user_name,repo,task,kind,text)
			SELECT now() - (%[1]d - i) * interval '1 second', 'seed-'||(i%%%[2]d), 'u'||((i%%%[2]d)%%%[3]d)||'@example.test',
			'User '||((i%%%[2]d)%%%[3]d), 'repo'||((i%%%[2]d)%%%[4]d), 'task'||((i%%%[2]d)%%7),
			(ARRAY['prompt','turn','turn','subagent','knowledge','session_start','session_end','question','answer'])[1+i%%9],
			%[5]s FROM generate_series(0,%[1]d) i`, events-1, sessions, users, repos, rtext(25, "i")),
		fmt.Sprintf(`INSERT INTO knowledge(ts,user_key,user_name,repo,task,session_id,kind,text)
			SELECT now() - (%[1]d - i) * interval '10 seconds', 'u'||(i%%%[2]d)||'@example.test', 'User '||(i%%%[2]d),
			'repo'||(i%%%[3]d), 'task', 'seed-'||(i%%1000), 'decision', 'decision '||i||': '||%[4]s
			FROM generate_series(0,%[1]d) i`, decisions-1, users, repos, rtext(15, "i")),
		`INSERT INTO docs(user_key,repo,source,ref,text) SELECT user_key, repo, kind, id::text, text FROM knowledge`,
		`INSERT INTO docs(user_key,repo,source,ref,text) SELECT user_key, repo, 'summary', id::text, text FROM events WHERE kind='turn'`,
		fmt.Sprintf(`INSERT INTO docs(user_key,repo,source,ref,text)
			SELECT s.user_key, s.repo, 'transcript', s.id, %s FROM sessions s, generate_series(1,10) c`, rtext(120, "c")),
		fmt.Sprintf(`INSERT INTO inbox(ts,from_user,from_name,to_user,to_name,repo,question,question_hash,auto_answer,status,
			answer,answered_at,expires_at,outcome_seen)
			SELECT now() - i * interval '1 minute', 'u'||(i%%%[1]d)||'@example.test', 'User', 'u'||((i+1)%%%[1]d)||'@example.test',
			'User', 'repo'||(i%%%[2]d), 'question '||i, md5(i::text), 'auto',
			(ARRAY['pending','delivered','answered','expired'])[1+i%%4],
			CASE WHEN i%%4=2 THEN 'answer' END, CASE WHEN i%%4=2 THEN now() END,
			now() + interval '1 day' - i * interval '1 minute', i%%8<>2 FROM generate_series(0,1999) i`, users, repos),
		`UPDATE sessions SET event_cursor=(SELECT max(id) FROM events)`,
		`ANALYZE`,
	}
	for _, q := range stmts {
		if _, err := pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", strings.SplitN(strings.TrimSpace(q), "\n", 2)[0], err)
		}
	}
	return nil
}

type bench struct {
	base         string
	repos, users int
	hc           *http.Client
	mu           sync.Mutex
	lat          map[string][]time.Duration
	errs         map[string]int
}

func (b *bench) record(kind string, d time.Duration, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		if b.errs == nil {
			b.errs = map[string]int{}
		}
		b.errs[kind]++
		if b.errs[kind] <= 3 {
			log.Printf("%s: %v", kind, err)
		}
		return
	}
	b.lat[kind] = append(b.lat[kind], d)
}

func (b *bench) call(kind, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		js, _ := json.Marshal(body)
		rd = bytes.NewReader(js)
	}
	req, _ := http.NewRequest(method, b.base+path, rd)
	t0 := time.Now()
	resp, err := b.hc.Do(req)
	if err == nil {
		var raw []byte
		raw, err = io.ReadAll(resp.Body)
		resp.Body.Close()
		if err == nil && resp.StatusCode != 200 {
			err = fmt.Errorf("HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(raw))
		}
		if err == nil && out != nil {
			err = json.Unmarshal(raw, out)
		}
	}
	b.record(kind, time.Since(t0), err)
	return err
}

func (b *bench) actor(u int) api.Actor {
	return api.Actor{Name: fmt.Sprintf("User %d", u), Email: fmt.Sprintf("u%d@example.test", u), Host: "bench", Agent: "claude"}
}

func randText(r *rand.Rand, n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = vocab[r.IntN(len(vocab))]
	}
	return strings.Join(w, " ")
}

// singlePhase: one client, requests one after another -> latency without contention.
func (b *bench) singlePhase(n int) {
	r := rand.New(rand.NewPCG(1, 2))
	run := time.Now().UnixNano()
	for i := range n {
		u := r.IntN(b.users)
		repo := fmt.Sprintf("repo%d", r.IntN(b.repos))
		sid := fmt.Sprintf("single-%d-%d", run, i)
		ev := api.Event{Type: api.SessionStart, SessionID: sid, Actor: b.actor(u), Repo: repo, Task: "t", Source: "startup"}
		_ = b.call("digest(session_start)", "POST", "/v1/events", ev, nil)
		ev.Type, ev.Text = api.Prompt, randText(r, 30)
		_ = b.call("prompt", "POST", "/v1/events", ev, nil)
		ev.Type, ev.Text = api.TurnEnd, randText(r, 60)+"\nDecision: "+randText(r, 8)
		_ = b.call("turn_end", "POST", "/v1/events", ev, nil)
		_ = b.call("now", "GET", "/v1/now?repo="+repo, nil, nil)
		_ = b.call("feed", "GET", fmt.Sprintf("/v1/feed?repo=%s&since_id=%d&limit=100", repo, 90_000+r.IntN(10_000)), nil, nil)
		to := (u + 1 + r.IntN(b.users-1)) % b.users
		_ = b.call("ask(search)", "POST", "/v1/ask", api.AskRequest{Actor: b.actor(u), ToUser: fmt.Sprintf("u%d@example.test", to),
			Question: randText(r, 12) + fmt.Sprintf(" %d-%d?", run, i), Repo: repo}, nil)
		_ = b.call("inbox", "GET", fmt.Sprintf("/v1/inbox?user=u%d@example.test", u), nil, nil)
	}
}

// loadPhase: each worker is one hook session sending prompt / subagent / turn_end events;
// readers hit now, feed, ask and reply at the same time.
func (b *bench) loadPhase(workers, readers int, rate float64, d time.Duration) time.Duration {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	run := time.Now().UnixNano()
	var wg sync.WaitGroup
	t0 := time.Now()
	for w := range workers {
		wg.Go(func() {
			r := rand.New(rand.NewPCG(uint64(w), uint64(run)))
			u := w % b.users
			repo := fmt.Sprintf("repo%d", w%b.repos)
			sid := fmt.Sprintf("load-%d-%d", run, w)
			n := 0
			send := func(kind string, ev api.Event) {
				if ctx.Err() != nil {
					return
				}
				n++
				ev.SessionID, ev.Actor, ev.Repo, ev.Task = sid, b.actor(u), repo, "t"
				ev.EventID = fmt.Sprintf("%s-%d", sid, n)
				_ = b.call(kind, "POST", "/v1/events", ev, nil)
				if r.IntN(50) == 0 { // a hook retry of the same event
					_ = b.call(kind+"(retry)", "POST", "/v1/events", ev, nil)
				}
				if rate > 0 {
					select {
					case <-ctx.Done():
					case <-time.After(time.Duration(float64(time.Second) / rate * (0.5 + r.Float64()))):
					}
				}
			}
			send("session_start", api.Event{Type: api.SessionStart, Source: "startup"})
			for turn := 0; ctx.Err() == nil; turn++ {
				send("prompt", api.Event{Type: api.Prompt, Text: randText(r, 30)})
				if r.IntN(3) == 0 {
					send("subagent_done", api.Event{Type: api.SubagentDone, AgentType: "explorer", Text: randText(r, 50)})
				}
				te := api.Event{Type: api.TurnEnd, Text: randText(r, 60)}
				if r.IntN(4) == 0 {
					te.Text += "\nDecision: " + randText(r, 10)
				}
				if turn%5 == 4 {
					te.Transcript = "USER: " + randText(r, 100) + "\nASSISTANT: " + randText(r, 300) + "\nUSER: " + randText(r, 50)
				}
				send("turn_end", te)
			}
			if ctx.Err() != nil {
				// do not count the session end against the window
				return
			}
		})
	}
	for rd := range readers {
		wg.Go(func() {
			r := rand.New(rand.NewPCG(uint64(1000+rd), uint64(run)))
			for i := 0; ctx.Err() == nil; i++ {
				u := r.IntN(b.users)
				repo := fmt.Sprintf("repo%d", r.IntN(b.repos))
				switch i % 4 {
				case 0:
					_ = b.call("now", "GET", "/v1/now?repo="+repo, nil, nil)
				case 1:
					_ = b.call("feed", "GET", fmt.Sprintf("/v1/feed?repo=%s&since_id=%d&limit=100", repo, 90_000+r.IntN(10_000)), nil, nil)
				case 2:
					// ask one of the load sessions' users so their prompts deliver questions
					to := r.IntN(min(workers, b.users))
					if to == u {
						to = (to + 1) % min(workers, b.users)
					}
					var ar api.AskResponse
					if b.call("ask(search)", "POST", "/v1/ask", api.AskRequest{Actor: b.actor(u),
						ToUser: fmt.Sprintf("u%d@example.test", to), Question: randText(r, 12) + fmt.Sprintf(" %d-%d-%d?", run, rd, i),
						Repo: repo}, &ar) == nil && r.IntN(2) == 0 {
						_ = b.call("reply", "POST", "/v1/reply", api.ReplyRequest{Actor: b.actor(to), QuestionID: ar.QuestionID,
							Answer: randText(r, 20)}, nil)
					}
				case 3:
					_ = b.call("inbox", "GET", fmt.Sprintf("/v1/inbox?user=u%d@example.test", u), nil, nil)
				}
				if rate > 0 {
					select {
					case <-ctx.Done():
					case <-time.After(time.Duration(float64(time.Second) / rate * (0.5 + r.Float64()))):
					}
				}
			}
		})
	}
	wg.Wait()
	return time.Since(t0)
}

type stat struct {
	N      int     `json:"n"`
	Errors int     `json:"errors,omitempty"`
	P50    float64 `json:"p50_ms"`
	P95    float64 `json:"p95_ms"`
	P99    float64 `json:"p99_ms"`
	Max    float64 `json:"max_ms"`
	RPS    float64 `json:"rps,omitempty"`
}

func (b *bench) summary(elapsed time.Duration) map[string]stat {
	out := map[string]stat{}
	var all []time.Duration
	hook := []time.Duration{}
	for k, v := range b.lat {
		slices.Sort(v)
		out[k] = mkstat(v, b.errs[k], elapsed)
		all = append(all, v...)
		if slices.Contains([]string{"session_start", "prompt", "subagent_done", "turn_end"}, k) {
			hook = append(hook, v...)
		}
	}
	for k, n := range b.errs {
		if _, ok := out[k]; !ok {
			out[k] = stat{Errors: n}
		}
	}
	slices.Sort(all)
	out["ALL"] = mkstat(all, 0, elapsed)
	if len(hook) > 0 {
		slices.Sort(hook)
		out["HOOK_EVENTS"] = mkstat(hook, 0, elapsed)
	}
	return out
}

func mkstat(v []time.Duration, errs int, elapsed time.Duration) stat {
	s := stat{N: len(v), Errors: errs}
	if len(v) == 0 {
		return s
	}
	q := func(p float64) float64 {
		i := min(int(p*float64(len(v))), len(v)-1)
		return float64(v[i].Microseconds()) / 1000
	}
	s.P50, s.P95, s.P99, s.Max = q(0.50), q(0.95), q(0.99), float64(v[len(v)-1].Microseconds())/1000
	if elapsed > 0 {
		s.RPS = float64(len(v)) / elapsed.Seconds()
	}
	return s
}

// explainPass sends one request of each kind against a populated repository.
func (b *bench) explainPass() {
	b.singlePhase(1)
	// a resumed session (updates path) and a second prompt with a non-empty cursor gap
	ev := api.Event{Type: api.SessionStart, SessionID: "seed-0", Actor: b.actor(0), Repo: "repo0", Task: "task0", Source: "resume"}
	_ = b.call("resume", "POST", "/v1/events", ev, nil)
	ev.Type, ev.Text = api.Prompt, "next step"
	_ = b.call("prompt", "POST", "/v1/events", ev, nil)
	_ = b.call("feed", "GET", "/v1/feed?since_id=0&limit=100", nil, nil)
}
