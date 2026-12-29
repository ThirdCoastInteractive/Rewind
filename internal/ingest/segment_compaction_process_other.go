//go:build !linux && !windows

package ingest

import (
	"os"
	"os/exec"
)

func configureSegmentCompactionProcessTree(cmd *exec.Cmd) func() error {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return cmd.Process.Kill()
	}
	return func() error { return nil }
}
