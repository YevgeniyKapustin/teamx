package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/enyonee/teamx/internal/client"
)

// healthTarget is the URL healthcheck probes and where it came from: --url, else the local
// listen address TEAMX_ADDR (as `serve` uses it), else the client configuration
// (TEAMX_URL, the config file, the default).
func healthTarget(flagURL string) (string, string) {
	if flagURL != "" {
		return strings.TrimRight(flagURL, "/"), "--url"
	}
	if addr := os.Getenv("TEAMX_ADDR"); addr != "" {
		host, port, err := net.SplitHostPort(addr)
		if err == nil {
			if host == "" || host == "0.0.0.0" || host == "::" {
				host = "127.0.0.1"
			}
			return "http://" + net.JoinHostPort(host, port), "TEAMX_ADDR"
		}
	}
	return client.LoadConfig().URL, urlSource()
}

// urlSource names where the client configuration took its URL from.
func urlSource() string {
	if os.Getenv("TEAMX_URL") != "" {
		return "TEAMX_URL"
	}
	if c := (client.Config{}); readConfig(&c) && c.URL != "" {
		return "config " + client.ConfigPath()
	}
	return "default (no TEAMX_URL, no " + client.ConfigPath() + ")"
}

func readConfig(c *client.Config) bool {
	b, err := os.ReadFile(client.ConfigPath())
	if err != nil {
		return false
	}
	return json.Unmarshal(b, c) == nil
}

func healthURL(flagURL string) string {
	u, _ := healthTarget(flagURL)
	return u
}

func healthcheckCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	u := fs.String("url", "", "server URL (default: TEAMX_ADDR, else TEAMX_URL, else the client configuration)")
	timeout := fs.Duration("timeout", 5*time.Second, "give up after this long")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	target, source := healthTarget(*u)
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	c := &client.Client{URL: target, HTTP: &http.Client{}}
	var out struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
	}
	t0 := time.Now()
	err := c.Do(ctx, "GET", "/health", nil, &out)
	ms := time.Since(t0).Milliseconds()
	if err != nil {
		what, hint := diagnose(err, target, *timeout)
		fmt.Fprintf(stderr, "teamx healthcheck: FAIL %s (URL from %s): %s\n", target, source, what)
		if hint != "" {
			fmt.Fprintln(stderr, "hint:", hint)
		}
		return 1
	}
	ver := out.Version
	if ver == "" {
		ver = "unknown (server older than v0.1.1)"
	}
	fmt.Fprintf(stdout, "ok: %s answers, server %s, database ok, latency %d ms (URL from %s)\n", target, ver, ms, source)
	return 0
}

// diagnose names what failed and suggests a next step.
func diagnose(err error, target string, timeout time.Duration) (string, string) {
	host := target
	if pu, perr := url.Parse(target); perr == nil && pu.Hostname() != "" {
		host = pu.Hostname()
	}
	internal := internalHost(host)
	vpn := ""
	if internal {
		vpn = "the address looks internal: are you on the office network or VPN?"
	}
	var he *client.HTTPError
	var dns *net.DNSError
	switch {
	case errors.As(err, &he):
		if he.Status == http.StatusServiceUnavailable {
			return fmt.Sprintf("HTTP %d: %s", he.Status, he.Msg), "the server runs but cannot reach its Postgres database: check the database and TEAMX_DATABASE_URL of `teamx serve`"
		}
		if he.Status == http.StatusNotFound {
			return fmt.Sprintf("HTTP %d: %s", he.Status, he.Msg), "something answers at this address but it is not a teamx server: check the URL"
		}
		return fmt.Sprintf("HTTP %d: %s", he.Status, he.Msg), "the server answered with an error: see its log"
	case errors.As(err, &dns):
		if vpn == "" {
			vpn = "if the server is on an internal network, connect to its VPN (internal names often resolve only there)"
		}
		return fmt.Sprintf("DNS: cannot resolve host %q", host), join("check the host name", vpn)
	case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
		return fmt.Sprintf("timeout: no answer within %s", timeout), join("a firewall may drop the connection or the server is overloaded", vpn)
	case errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, wsaeConnRefused):
		if loopback(host) {
			return "connection refused", "nothing listens there: start the server (`teamx serve` or docker compose up)"
		}
		return "connection refused", join("the host is up but nothing listens on that port: check the port and that the server runs", vpn)
	}
	return "connection failed: " + err.Error(), vpn
}

// wsaeConnRefused is WSAECONNREFUSED, the error Windows returns for a refused connection
// (syscall.ECONNREFUSED there is an invented value no call returns); elsewhere no call returns it.
const wsaeConnRefused = syscall.Errno(10061)

func join(a, b string) string {
	if b == "" {
		return a
	}
	return a + "; " + b
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// internalHost reports an address that is usually reachable only from inside a network.
func internalHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	if !strings.Contains(host, ".") {
		return host != "localhost"
	}
	for _, suf := range []string{".local", ".lan", ".internal", ".corp", ".home", ".intranet"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}
