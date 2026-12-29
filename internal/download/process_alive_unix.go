//go:build !windows

package download

import (
	"os"
	"syscall"
)

func downloadProcessAlive(pid int64) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(int(pid))
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	return err == nil || err != syscall.ESRCH
}

// downloadProcessGroupAlive also catches downloader children left behind if
// their command leader exits unexpectedly.
func downloadProcessGroupAlive(pid int64) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(-int(pid), 0)
	return err == nil || err != syscall.ESRCH
}
