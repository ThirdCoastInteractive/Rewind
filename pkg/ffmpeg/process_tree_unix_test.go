package ffmpeg

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const processTreeHelperEnv = "REWIND_FFMPEG_PROCESS_TREE_HELPER"
const processTreePIDEnv = "REWIND_FFMPEG_PROCESS_TREE_PID_FILE"

func TestKillProcessTreeStopsParentPromptly(t *testing.T) {
	cmd, readChild := newTreeCommand(t, nil)
	configureProcessTree(cmd)
	wait := startTree(t, cmd)
	child := awaitChild(t, cmd, readChild)
	t.Cleanup(func() { _ = killPID(child) })
	started := time.Now()
	if err := killProcessTree(cmd); err != nil {
		t.Fatal(err)
	}
	awaitExit(t, wait, started)
	awaitChildExit(t, child, started)
}

func TestRunnerCancelKillsProcessTree(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd, readChild := newTreeCommand(t, ctx)
	armProcessTree(cmd)
	wait := startTree(t, cmd)
	child := awaitChild(t, cmd, readChild)
	t.Cleanup(func() { _ = killPID(child) })
	started := time.Now()
	cancel()
	awaitExit(t, wait, started)
	awaitChildExit(t, child, started)
}

// Process-group termination does not guarantee that the parent exits last.
func awaitChildExit(t *testing.T, child int, started time.Time) {
	t.Helper()
	for pidAlive(child) {
		if time.Since(started) >= 5*time.Second {
			t.Fatalf("child process %d survived cancellation", child)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestProcessTreeHelper is re-executed as the synthetic parent and child.
func TestProcessTreeHelper(t *testing.T) {
	switch os.Getenv(processTreeHelperEnv) {
	case "child":
		for {
			time.Sleep(time.Hour)
		}
	case "parent":
		child := exec.Command(os.Args[0], "-test.run=^TestProcessTreeHelper$")
		child.Env = processTreeEnv("child", os.Getenv(processTreePIDEnv))
		child.Stdout, child.Stderr = nil, nil
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Getenv(processTreePIDEnv), []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			_ = child.Process.Kill()
			t.Fatal(err)
		}
		_, _ = child.Process.Wait()
		select {}
	}
}

func processTreeEnv(role, pidPath string) []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, processTreeHelperEnv+"=") || strings.HasPrefix(entry, processTreePIDEnv+"=") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, processTreeHelperEnv+"="+role, processTreePIDEnv+"="+pidPath)
}

func newTreeCommand(t *testing.T, ctx context.Context) (*exec.Cmd, func(*exec.Cmd) (int, error)) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	var cmd *exec.Cmd
	if ctx != nil {
		cmd = exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcessTreeHelper$")
	} else {
		cmd = exec.Command(os.Args[0], "-test.run=^TestProcessTreeHelper$")
	}
	cmd.Env = processTreeEnv("parent", pidFile)
	read := func(*exec.Cmd) (int, error) {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(strings.TrimSpace(string(data)))
	}
	return cmd, read
}

func startTree(t *testing.T, cmd *exec.Cmd) func() error {
	t.Helper()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	var waitErr error
	wait := func() error { once.Do(func() { waitErr = cmd.Wait() }); return waitErr }
	t.Cleanup(func() { _ = killProcessTree(cmd); _ = wait() })
	return wait
}

func awaitExit(t *testing.T, wait func() error, started time.Time) {
	t.Helper()
	done := make(chan struct{})
	go func() { _ = wait(); close(done) }()
	select {
	case <-done:
		if time.Since(started) > 5*time.Second {
			t.Fatal("process tree took longer than five seconds to stop")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("process tree did not stop within five seconds")
	}
}

func awaitChild(t *testing.T, cmd *exec.Cmd, read func(*exec.Cmd) (int, error)) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		pid, err := read(cmd)
		if err == nil && pid > 0 {
			return pid
		}
		last = err
		time.Sleep(50 * time.Millisecond)
	}
	if last != nil {
		t.Fatalf("child process did not report its pid: %v", last)
	}
	t.Fatal("child process did not report its pid")
	return 0
}

func pidAlive(pid int) bool {
	if runtime.GOOS == "windows" {
		return pidAliveWindows(pid)
	}
	// A container's PID 1 may leave exited children waiting to be reaped.
	// kill -0 still succeeds for those processes.
	if runtime.GOOS == "linux" {
		if status, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status"); err == nil && strings.Contains(string(status), "\nState:\tZ") {
			return false
		}
	}
	return exec.Command("kill", "-0", strconv.Itoa(pid)).Run() == nil
}

func killPID(pid int) error {
	if pid <= 0 {
		return nil
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	err = process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
