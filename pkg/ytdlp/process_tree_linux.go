//go:build linux

package ytdlp

import (
	"fmt"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
)

func configureCommandProcessTree(cmd *exec.Cmd) func() error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 5 * time.Second
	var cancelled atomic.Bool
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		pid := cmd.Process.Pid
		cancelled.Store(true)
		if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
			return err
		}
		return nil
	}
	return func() error {
		if !cancelled.Load() || cmd.Process == nil {
			return nil
		}
		pgid := cmd.Process.Pid
		deadline := time.Now().Add(2 * time.Second)
		for processGroupExists(pgid) && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		if processGroupExists(pgid) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		deadline = time.Now().Add(3 * time.Second)
		for processGroupExists(pgid) && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		if processGroupExists(pgid) {
			return fmt.Errorf("%w: pgid %d", ErrProcessTreeStillRunning, pgid)
		}
		return nil
	}
}

func processGroupExists(pgid int) bool {
	err := syscall.Kill(-pgid, 0)
	return err == nil || err == syscall.EPERM
}
