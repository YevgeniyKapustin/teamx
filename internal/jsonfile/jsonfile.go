// Package jsonfile edits JSON configuration files of agents safely: numbers are preserved,
// a changed file is backed up first and replaced atomically with its original mode.
package jsonfile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"
)

// File is a JSON object loaded from disk.
type File struct {
	Path     string
	Data     map[string]any
	original []byte // nil when the file did not exist
}

// Load reads path; a missing or empty file yields an empty object.
func Load(path string) (*File, error) {
	f := &File{Path: path, Data: map[string]any{}}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	f.original = b
	if len(bytes.TrimSpace(b)) == 0 {
		return f, nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: JSON object expected", path)
	}
	f.Data = m
	return f, nil
}

// Exists reports whether the file existed when loaded.
func (f *File) Exists() bool { return f.original != nil }

// Changed reports whether Data differs from what was loaded.
func (f *File) Changed() bool {
	if f.original == nil {
		return true
	}
	return !reflect.DeepEqual(decodeAgain(f.original), decodeAgain(mustMarshal(f.Data)))
}

func mustMarshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func decodeAgain(b []byte) map[string]any {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	m := map[string]any{}
	_ = dec.Decode(&m)
	return m
}

// Save writes Data if it changed. It appends what it did to changes.
func (f *File) Save(dryRun bool, changes *[]string) error {
	if !f.Changed() {
		return nil
	}
	if dryRun {
		*changes = append(*changes, "would update "+f.Path)
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(f.Data); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
		return err
	}
	return Replace(f.Path, f.original, buf.Bytes(), 0o600, changes)
}

// Replace writes data to path atomically. When old is not nil (the file existed with that
// content) it is first saved to a new backup next to the file and the file's mode is kept;
// otherwise the file is created with mode. A symbolic link is followed and the file it
// points to is replaced, so a config linked from a dotfiles repository stays a link. A
// backup never overwrites an earlier one.
func Replace(path string, old, data []byte, mode os.FileMode, changes *[]string) error {
	real, err := resolve(path)
	if err != nil {
		return err
	}
	if old != nil {
		if st, err := os.Stat(real); err == nil {
			mode = st.Mode().Perm()
		}
		backup, err := writeBackup(real, old, mode)
		if err != nil {
			return err
		}
		*changes = append(*changes, "backup "+backup)
	}
	tmp, err := os.CreateTemp(filepath.Dir(real), "."+filepath.Base(real)+".teamx-tmp-*")
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), real); err != nil {
		return err
	}
	done = true
	*changes = append(*changes, "updated "+path)
	return nil
}

// resolve follows symbolic links to the file that is really written; a path that does not
// exist yet is used as is, a link to a missing file is an error.
func resolve(path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err == nil {
		return real, nil
	}
	if st, lerr := os.Lstat(path); lerr == nil && st.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s: cannot follow symbolic link: %w", path, err)
	}
	if os.IsNotExist(err) {
		return path, nil
	}
	return "", err
}

// writeBackup stores old in <real>.teamx-backup-<time>[-N], never replacing an existing file.
func writeBackup(real string, old []byte, mode os.FileMode) (string, error) {
	base := fmt.Sprintf("%s.teamx-backup-%s", real, time.Now().Format("20060102-150405"))
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(old); err != nil {
			f.Close()
			return "", err
		}
		return name, f.Close()
	}
}
