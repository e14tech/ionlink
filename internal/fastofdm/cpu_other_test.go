//go:build !unix

package fastofdm

import "time"

func processCPUTime() (time.Duration, string) {
	return time.Duration(time.Now().UnixNano()), "wall-clock fallback (Getrusage is Unix-only)"
}
