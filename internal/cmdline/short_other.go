//go:build !windows

package cmdline

func shortPathName(p string) string { return p }
