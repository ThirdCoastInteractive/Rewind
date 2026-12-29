//go:build linux

package ingest

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
)

func configureSegmentCompactionProcessTree(cmd *exec.Cmd) func() error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var cancelled atomic.Bool
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		cancelled.Store(true)
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return func() error {
		if !cancelled.Load() || cmd.Process == nil {
			return nil
		}
		pgid := cmd.Process.Pid
		waitProcessGroup(pgid, 2*time.Second)
		if processGroupExists(pgid) {
			if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				return fmt.Errorf("kill segment compaction process group %d: %w", pgid, err)
			}
		}
		if waitProcessGroup(pgid, 3*time.Second) {
			return fmt.Errorf("segment compaction process group %d remained alive after SIGKILL", pgid)
		}
		return nil
	}
}

func processGroupExists(pgid int) bool {
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitProcessGroup(pgid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for processGroupExists(pgid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	return processGroupExists(pgid)
}
