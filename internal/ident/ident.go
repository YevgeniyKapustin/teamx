// Package ident derives who is working (git identity + host) and where (repository, task)
// from the local machine, without asking the user anything.
package ident

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/enyonee/teamx/internal/api"
)

func git(cwd string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Actor returns the person behind this machine: TEAMX_USER_NAME / TEAMX_USER_EMAIL override
// `git config user.name` / `user.email`; the host is the hostname (TEAMX_HOST overrides).
func Actor(cwd, agent string) api.Actor {
	name := os.Getenv("TEAMX_USER_NAME")
	if name == "" {
		name = git(cwd, "config", "user.name")
	}
	email := os.Getenv("TEAMX_USER_EMAIL")
	if email == "" {
		email = git(cwd, "config", "user.email")
	}
	host := os.Getenv("TEAMX_HOST")
	if host == "" {
		host, _ = os.Hostname()
	}
	if name == "" && email == "" {
		name = os.Getenv("USER")
	}
	return api.Actor{Name: name, Email: email, Host: host, Agent: agent}
}

// Repo identifies the repository across clones: TEAMX_REPO, else the normalised origin URL,
// else the name of the top-level directory.
func Repo(cwd string) string {
	if r := os.Getenv("TEAMX_REPO"); r != "" {
		return r
	}
	if u := git(cwd, "config", "--get", "remote.origin.url"); u != "" {
		if n := NormalizeRemote(u); n != "" {
			return n
		}
	}
	top := git(cwd, "rev-parse", "--show-toplevel")
	if top == "" {
		top, _ = filepath.Abs(cwd)
	}
	return filepath.Base(top)
}

// TopLevel is the root directory of the git work tree containing dir ("" outside one).
func TopLevel(dir string) string { return git(dir, "rev-parse", "--show-toplevel") }

// Task is TEAMX_TASK, else the current git branch (the short commit id when detached).
func Task(cwd string) string {
	if t := os.Getenv("TEAMX_TASK"); t != "" {
		return t
	}
	if b := git(cwd, "symbolic-ref", "--short", "-q", "HEAD"); b != "" {
		return b
	}
	return git(cwd, "rev-parse", "--short", "HEAD")
}

var scpLike = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):(.+)$`)

// NormalizeRemote turns any form of a git remote URL into "host/path" without credentials,
// port, scheme or ".git", lower-cased, so every clone of a repository maps to one id:
//
//	git@github.com:Org/Repo.git, https://user:pw@github.com/org/repo, ssh://git@github.com:22/org/repo.git
//	→ github.com/org/repo
func NormalizeRemote(u string) string {
	u = strings.TrimSpace(u)
	if u == "" {
		return ""
	}
	var host, path string
	if i := strings.Index(u, "://"); i >= 0 {
		rest := u[i+3:]
		scheme := strings.ToLower(u[:i])
		if scheme == "file" {
			return localName(rest)
		}
		if j := strings.Index(rest, "/"); j >= 0 {
			host, path = rest[:j], rest[j+1:]
		} else {
			host = rest
		}
		if k := strings.LastIndex(host, "@"); k >= 0 {
			host = host[k+1:]
		}
		if k := strings.Index(host, ":"); k >= 0 {
			host = host[:k]
		}
	} else if m := scpLike.FindStringSubmatch(u); m != nil && !strings.HasPrefix(u, "/") && !strings.HasPrefix(u, ".") {
		host, path = m[1], m[2]
	} else {
		return localName(u)
	}
	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	if host == "" {
		return strings.ToLower(path)
	}
	if path == "" {
		return strings.ToLower(host)
	}
	return strings.ToLower(host + "/" + path)
}

func localName(p string) string {
	p = strings.TrimSuffix(strings.TrimRight(p, "/"), ".git")
	return strings.ToLower(filepath.Base(p))
}
