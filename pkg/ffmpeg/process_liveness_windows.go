//go:build windows

package ffmpeg

import "syscall"

func pidAliveWindows(pid int) bool {
	handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if err == syscall.Errno(87) {
			return false
		}
		// An access error cannot prove that the process is gone.
		return true
	}
	defer syscall.CloseHandle(handle)
	state, err := syscall.WaitForSingleObject(handle, 0)
	return err != nil || state == syscall.WAIT_TIMEOUT
}
