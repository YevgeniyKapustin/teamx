package jsonfile

import (
	"errors"
	"os"
	"syscall"
	"time"
)

const errorSharingViolation = syscall.Errno(32)

// rename replaces to with from. Windows refuses while another process (the agent reading its
// config, an antivirus scan) holds the target open without delete sharing, so a refused
// rename is retried for about two seconds.
func rename(from, to string) error {
	var err error
	for wait := 10 * time.Millisecond; ; wait *= 2 {
		if err = os.Rename(from, to); err == nil ||
			!(errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errorSharingViolation)) || wait > time.Second {
			return err
		}
		time.Sleep(wait)
	}
}
