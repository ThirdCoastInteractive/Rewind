//go:build linux

package ytdlp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCommandCancellationWaitsForIgnoringChild(t *testing.T) {
	dir := t.TempDir()
	pidFile, writes := filepath.Join(dir, "child.pid"), filepath.Join(dir, "writes")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", `sh -c 'trap "" TERM; while :; do echo x >> "$1"; sleep .05; done' sh "$2" >/dev/null 2>&1 & echo $! > "$1"; wait`, "sh", pidFile, writes)
	finishTree := configureCommandProcessTree(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("kill", "-KILL", "--", "-"+strconv.Itoa(cmd.Process.Pid)).Run() })
	// The parent reports a PID before the child installs its signal handler.
	// Wait for the first write before exercising cancellation.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if info, err := os.Stat(writes); err == nil && info.Size() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if info, err := os.Stat(writes); err != nil || info.Size() == 0 {
		cancel()
		_ = cmd.Wait()
		finishTree()
		t.Fatal("child did not begin writing")
	}
	childBytes, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(childBytes)))
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	_ = cmd.Wait()
	finishTree()
	before, err := os.Stat(writes)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	after, err := os.Stat(writes)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() {
		t.Fatalf("child %d continued writing after command cancellation: %d -> %d", childPID, before.Size(), after.Size())
	}
}
