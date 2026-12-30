//go:build unix

package fastofdm

import (
	"syscall"
	"time"
)

func processCPUTime() (time.Duration, string) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, "process CPU time unavailable"
	}
	ns := timevalNano(ru.Utime) + timevalNano(ru.Stime)
	return time.Duration(ns), "process CPU time from syscall.Getrusage"
}

func timevalNano(tv syscall.Timeval) int64 {
	return int64(tv.Sec)*1e9 + int64(tv.Usec)*1e3
}
