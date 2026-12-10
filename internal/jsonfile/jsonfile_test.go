package jsonfile

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A config kept in a dotfiles repository and linked into place stays a link: the real file
// is updated and the link is left alone.
func TestSaveKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "settings.json")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte(`{"a": 1}`), 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "settings.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create a symbolic link here (Windows needs developer mode or admin): %v", err)
	}
	f, err := Load(link)
	if err != nil {
		t.Fatal(err)
	}
	f.Data["b"] = 2
	var changes []string
	if err := f.Save(false, &changes); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced by a regular file: %v %v", st.Mode(), err)
	}
	b, _ := os.ReadFile(real)
	if !strings.Contains(string(b), `"b": 2`) {
		t.Fatalf("real file not updated: %s", b)
	}
	if st, _ := os.Stat(real); runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 { // Windows keeps no Unix modes
		t.Fatalf("mode: %v", st.Mode().Perm())
	}
}

// Two saves within one second keep two backups: the first original is not overwritten.
func TestBackupsNeverOverwritten(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(p, []byte(`{"v": "first"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"second", "third"} {
		f, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		f.Data["v"] = v
		var changes []string
		if err := f.Save(false, &changes); err != nil {
			t.Fatal(err)
		}
	}
	backups, _ := filepath.Glob(p + ".teamx-backup-*")
	var all string
	for _, b := range backups {
		c, _ := os.ReadFile(b)
		all += string(c)
	}
	if len(backups) != 2 || !strings.Contains(all, "first") || !strings.Contains(all, "second") {
		t.Fatalf("backups %v: %s", backups, all)
	}
	if tmp, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*teamx-tmp*")); len(tmp) != 0 {
		t.Fatalf("temporary files left: %v", tmp)
	}
}
