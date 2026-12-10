package jsonfile

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A target held open by another reader (the agent, an antivirus scan) is replaced once it is
// released, instead of failing the install.
func TestRenameWaitsForOpenTarget(t *testing.T) {
	dir := t.TempDir()
	to, from := filepath.Join(dir, "settings.json"), filepath.Join(dir, "new.json")
	if err := os.WriteFile(to, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(from, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(150 * time.Millisecond); held.Close() }()
	if err := rename(from, to); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if b, _ := os.ReadFile(to); string(b) != "new" {
		t.Fatalf("target holds %q", b)
	}
}
