package hook

import (
	"os"
	"time"
)

// DownStatus reports the hooks' circuit breaker: the server URL they currently skip and for how
// much longer. left is 0 when the breaker is not tripped; url is the recorded URL, if any.
func DownStatus() (url string, left time.Duration) {
	b, err := readDownFile()
	if err != nil {
		return "", 0
	}
	url = string(b)
	return url, downLeft(url)
}

func readDownFile() ([]byte, error) { return os.ReadFile(downFile()) }
