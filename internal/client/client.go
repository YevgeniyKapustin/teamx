// Package client talks to the teamx server: configuration and JSON over HTTP.
// It imports only the standard library so hooks start fast.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/enyonee/teamx/internal/api"
)

// DefaultURL is used when neither TEAMX_URL nor the config file names a server.
const DefaultURL = "http://127.0.0.1:8765"

// Config is the client configuration file (~/.config/teamx/config.json).
type Config struct {
	URL string `json:"url"`
	// PrivateRepos: normalised repositories (glob, `*` matches any text) whose sessions are
	// private: they read the team's context but publish nothing. PrivatePaths: directories
	// (`~` allowed; everything below counts, `=dir` only the directory itself) with the same effect.
	PrivateRepos []string `json:"private_repos,omitempty"`
	PrivatePaths []string `json:"private_paths,omitempty"`
}

// ConfigPath is TEAMX_CONFIG, else $XDG_CONFIG_HOME/teamx/config.json, else
// ~/.config/teamx/config.json (on Windows %APPDATA%\teamx\config.json).
func ConfigPath() string {
	if p := os.Getenv("TEAMX_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(BaseDir("XDG_CONFIG_HOME", ".config", "APPDATA", "Roaming"), "teamx", "config.json")
}

// BaseDir is the per-user base directory: the XDG variable xdg when set, else on Windows the
// variable win (APPDATA, LOCALAPPDATA) or <home>\AppData\<winDir>, else <home>/<unixDir>.
func BaseDir(xdg, unixDir, win, winDir string) string {
	if d := os.Getenv(xdg); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		if d := os.Getenv(win); d != "" {
			return d
		}
		return filepath.Join(home, "AppData", winDir)
	}
	return filepath.Join(home, unixDir)
}

// LoadConfig reads the config file; TEAMX_URL overrides the URL.
func LoadConfig() Config {
	var c Config
	if b, err := os.ReadFile(ConfigPath()); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if u := os.Getenv("TEAMX_URL"); u != "" {
		c.URL = u
	}
	if c.URL == "" {
		c.URL = DefaultURL
	}
	c.URL = strings.TrimRight(c.URL, "/")
	return c
}

// SaveConfig writes the config file with mode 0600 and returns its path.
func SaveConfig(c Config) (string, error) {
	p := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	c.URL = strings.TrimRight(c.URL, "/")
	// keep the private lists of an existing config: install saves only the URL
	if old, err := os.ReadFile(p); err == nil {
		var prev Config
		if json.Unmarshal(old, &prev) == nil {
			if c.PrivateRepos == nil {
				c.PrivateRepos = prev.PrivateRepos
			}
			if c.PrivatePaths == nil {
				c.PrivatePaths = prev.PrivatePaths
			}
		}
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return p, os.WriteFile(p, append(b, '\n'), 0o600)
}

// Client calls the server.
type Client struct {
	URL  string
	HTTP *http.Client
}

// New returns a client for the configured server.
func New() *Client {
	return &Client{URL: LoadConfig().URL, HTTP: &http.Client{}}
}

// HTTPError is a non-2xx answer from the server.
type HTTPError struct {
	Status int
	Msg    string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Msg) }

// IsHTTP reports whether err is an answer from the server (as opposed to a network failure).
func IsHTTP(err error) bool {
	var h *HTTPError
	return errors.As(err, &h)
}

// Do sends in as JSON (nil for no body) and decodes the answer into out (nil to discard).
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e api.ErrorResponse
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
		return &HTTPError{Status: resp.StatusCode, Msg: e.Error}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}
