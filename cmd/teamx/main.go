// Command teamx shares the working context of coding agents across a team.
//
//	teamx serve                                  HTTP API server (Postgres)
//	teamx hook --agent claude <Event>            agent hook: native JSON on stdin
//	teamx mcp [--agent claude]                   stdio MCP server with the team tools
//	teamx install --agent claude [--scope user|project] [--url URL]
//	teamx uninstall --agent claude [--scope user|project]
//	teamx healthcheck [--url URL]                exit 0 when the server and its database answer
//	teamx spool flush                            deliver events queued by short-lived hooks
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/enyonee/teamx/internal/adapter"
	_ "github.com/enyonee/teamx/internal/adapter/claude"
	_ "github.com/enyonee/teamx/internal/adapter/codex"
	_ "github.com/enyonee/teamx/internal/adapter/hermes"
	"github.com/enyonee/teamx/internal/client"
	"github.com/enyonee/teamx/internal/core"
	"github.com/enyonee/teamx/internal/hook"
	"github.com/enyonee/teamx/internal/mcp"
	"github.com/enyonee/teamx/internal/server"
	"github.com/enyonee/teamx/internal/spool"
)

var version = "dev"

const usage = `teamx — shared working context for a team's coding agents

Usage:
  teamx serve [--addr 127.0.0.1:8765] [--database-url URL]
  teamx hook --agent <agent> <native-event>     (reads the hook JSON on stdin)
  teamx mcp [--agent <agent>]
  teamx install --agent <agent> [--scope user|project] [--project-dir DIR] [--url URL] [--dry-run]
  teamx uninstall --agent <agent> [--scope user|project] [--project-dir DIR] [--dry-run]
  teamx healthcheck [--url URL]                 (exit 0 when GET /health answers 200; for containers)
  teamx spool flush                             (deliver events queued by short-lived hooks)
  teamx version

Environment:
  TEAMX_URL           server URL for hooks and MCP (default: config file, else ` + client.DefaultURL + `)
  TEAMX_DATABASE_URL  Postgres URL for serve
  TEAMX_ADDR          listen address for serve (default 127.0.0.1:8765)
  TEAMX_SPOOL         local outbox of deferred hook events (default ~/.local/state/teamx/spool)
  TEAMX=off           disable hooks
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "serve":
		err = serve(args)
	case "hook":
		os.Exit(hookCmd(args))
	case "mcp":
		err = mcpCmd(args)
	case "spool":
		err = spoolCmd(args)
	case "healthcheck":
		os.Exit(healthcheckCmd(args))
	case "install", "uninstall":
		err = installCmd(cmd, args)
	case "version", "--version":
		fmt.Println("teamx", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "teamx:", err)
		os.Exit(1)
	}
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", env("TEAMX_ADDR", "127.0.0.1:8765"), "listen address")
	dbURL := fs.String("database-url", env("TEAMX_DATABASE_URL", os.Getenv("DATABASE_URL")), "Postgres URL")
	digest := fs.Int("digest-chars", 2500, "size bound of the session-start digest")
	ttl := fs.Duration("question-ttl", 24*time.Hour, "an unanswered question expires after this long")
	hops := fs.Int("max-hops", 4, "longest chain of questions asked while answering questions")
	idle := fs.Duration("session-idle", 2*time.Hour, "close an active session after this long without events")
	_ = fs.Parse(args)
	if *dbURL == "" {
		return errors.New("database URL is not set: pass --database-url or set TEAMX_DATABASE_URL")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := core.NewPool(ctx, *dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	applied, err := core.Migrate(ctx, pool)
	if err != nil {
		return err
	}
	if len(applied) > 0 {
		log.Info("migrations applied", "versions", applied)
	}
	svc := core.New(pool, core.Config{DigestChars: *digest, QuestionTTL: *ttl, MaxHops: *hops, SessionIdle: *idle})
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := svc.Sweep(ctx); err != nil && ctx.Err() == nil {
					log.Warn("sweep failed", "err", err)
				}
			}
		}
	}()
	srv := &http.Server{Addr: *addr, Handler: server.Handler(svc, pool.Ping, log),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("teamx listening", "addr", *addr, "version", version)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shut)
}

func hookCmd(args []string) int {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	agent := fs.String("agent", "claude", "agent adapter")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: teamx hook --agent <agent> <native-event>")
		return 0 // fail open even on a bad command line
	}
	return hook.Run(*agent, fs.Arg(0), os.Stdin, os.Stdout, os.Stderr, client.New())
}

// healthURL is --url, else the local listen address TEAMX_ADDR (as `serve` uses it), else the
// configured client URL.
func healthURL(flagURL string) string {
	if flagURL != "" {
		return strings.TrimRight(flagURL, "/")
	}
	if addr := os.Getenv("TEAMX_ADDR"); addr != "" {
		host, port, err := net.SplitHostPort(addr)
		if err == nil {
			if host == "" || host == "0.0.0.0" || host == "::" {
				host = "127.0.0.1"
			}
			return "http://" + net.JoinHostPort(host, port)
		}
	}
	return client.LoadConfig().URL
}

func healthcheckCmd(args []string) int {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	u := fs.String("url", "", "server URL (default: TEAMX_ADDR, else the client configuration)")
	timeout := fs.Duration("timeout", 5*time.Second, "give up after this long")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	c := &client.Client{URL: healthURL(*u), HTTP: &http.Client{}}
	if err := c.Do(ctx, "GET", "/health", nil, nil); err != nil {
		fmt.Fprintln(os.Stderr, "teamx healthcheck:", err)
		return 1
	}
	return 0
}

func spoolCmd(args []string) error {
	if len(args) != 1 || args[0] != "flush" {
		return errors.New("usage: teamx spool flush")
	}
	r, err := spool.Flush(context.Background(), spool.Dir(), client.New())
	if err == nil && (r.Sent > 0 || r.Dropped > 0 || r.Kept > 0) {
		fmt.Printf("sent %d, dropped %d, kept %d\n", r.Sent, r.Dropped, r.Kept)
	}
	return err
}

func mcpCmd(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	agent := fs.String("agent", "", "agent name recorded with the actor")
	_ = fs.Parse(args)
	cwd, _ := os.Getwd()
	mcp.Version = version
	s := &mcp.Server{Client: client.New(), Cwd: cwd, Agent: *agent}
	return s.Serve(os.Stdin, os.Stdout)
}

func installCmd(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	agent := fs.String("agent", "", "agent: "+fmt.Sprint(adapter.Names()))
	scope := fs.String("scope", "user", "user or project")
	dir := fs.String("project-dir", "", "project root for --scope project (default: current directory)")
	url := fs.String("url", "", "server URL to save in the client config (install only)")
	dry := fs.Bool("dry-run", false, "show what would change")
	_ = fs.Parse(args)
	a, err := adapter.Get(*agent)
	if err != nil {
		return err
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(bin); err == nil {
		bin = r
	}
	opts := adapter.InstallOptions{Scope: *scope, ProjectDir: *dir, Binary: bin, DryRun: *dry}
	var changes []string
	if cmd == "install" {
		changes, err = a.Install(opts)
		if err == nil && *url != "" {
			if *dry {
				changes = append(changes, "would save server URL to "+client.ConfigPath())
			} else {
				p, serr := client.SaveConfig(client.Config{URL: *url})
				if serr != nil {
					return serr
				}
				changes = append(changes, "saved server URL to "+p)
			}
		}
	} else {
		changes, err = a.Uninstall(opts)
	}
	for _, c := range changes {
		fmt.Println(c)
	}
	if err == nil && len(changes) == 0 {
		fmt.Println("nothing to change")
	}
	return err
}
