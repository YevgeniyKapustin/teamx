//go:build !windows

package jsonfile

import "os"

func rename(from, to string) error { return os.Rename(from, to) }
