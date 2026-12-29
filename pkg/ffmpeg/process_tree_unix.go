//go:build unix

package ffmpeg

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func configureProcessTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == nil {
		return nil
	}
	// ESRCH means the group is already gone, or this pid was never a leader.
	// Fall back to the process itself so a missed Setpgid still stops it.
	if errors.Is(err, syscall.ESRCH) {
		if killErr := cmd.Process.Kill(); killErr == nil {
			return nil
		}
		return os.ErrProcessDone
	}
	return err
}
