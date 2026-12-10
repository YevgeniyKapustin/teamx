package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The bench drops schemas with -seed, so it never picks a database up from the environment:
// TEAMX_DATABASE_URL usually points at the team's real server.
func TestRequiresExplicitDB(t *testing.T) {
	if os.Getenv("TEAMX_BENCH_MAIN") == "1" {
		os.Args = []string{"teamx-bench", "-seed", "-duration", "0", "-single", "0"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRequiresExplicitDB$")
	cmd.Env = append(os.Environ(), "TEAMX_BENCH_MAIN=1", "TEAMX_DATABASE_URL=postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "-db is required") {
		t.Fatalf("bench ran without -db: %v\n%s", err, out)
	}
}
