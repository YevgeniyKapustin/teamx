package client

import (
	"path/filepath"
	"testing"
)

func TestSaveConfigKeepsPrivateLists(t *testing.T) {
	t.Setenv("TEAMX_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("TEAMX_URL", "")
	if _, err := SaveConfig(Config{URL: "http://a", PrivateRepos: []string{"x/y"}, PrivatePaths: []string{"~/n"}}); err != nil {
		t.Fatal(err)
	}
	// install saves only the URL: the private lists must survive
	if _, err := SaveConfig(Config{URL: "http://b"}); err != nil {
		t.Fatal(err)
	}
	c := LoadConfig()
	if c.URL != "http://b" || len(c.PrivateRepos) != 1 || len(c.PrivatePaths) != 1 {
		t.Fatalf("%+v", c)
	}
}
