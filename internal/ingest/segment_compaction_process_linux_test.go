//go:build linux

package ingest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSegmentCompactionCancellationStopsWritingChildProcess(t *testing.T) {
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "child.pid")
	writesPath := filepath.Join(dir, "partial-spool")
	archivePath := filepath.Join(dir, "published.mp4")
	if err := os.WriteFile(archivePath, []byte("immutable archive fixture"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	script := `sh -c 'trap "" TERM; echo $$ > "$1"; while :; do echo x >> "$2"; sleep .03; done' sh "$1" "$2" >/dev/null 2>&1 & wait`
	done := make(chan struct {
		out  []byte
		code int
		err  error
	}, 1)
	go func() {
		out, code, err := runSegmentCompactionCommand(ctx, "sh", "-c", script, "sh", pidPath, writesPath)
		done <- struct {
			out  []byte
			code int
			err  error
		}{out, code, err}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(pidPath); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(pidPath); err != nil {
		t.Fatal("child process did not start")
	}
	cancel()
	select {
	case result := <-done:
		if result.err == nil {
			t.Fatal("cancelled command unexpectedly succeeded")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("process tree did not stop within bounded cancellation period")
	}
	before, err := os.Stat(writesPath)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	after, err := os.Stat(writesPath)
	if err != nil {
		t.Fatal(err)
	}
	if before.Size() != after.Size() {
		t.Fatalf("child continued writing after cancellation: %d -> %d", before.Size(), after.Size())
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil || string(archive) != "immutable archive fixture" {
		t.Fatalf("published archive changed: %q err=%v", archive, err)
	}
}

func TestSegmentCompactionCommandBoundsCapturedOutput(t *testing.T) {
	out, code, err := runSegmentCompactionCommand(context.Background(), "sh", "-c", "head -c 100000 /dev/zero")
	if err != nil || code != 0 {
		t.Fatalf("command code=%d err=%v", code, err)
	}
	if len(out) != segmentCompactionOutputLimit {
		t.Fatalf("captured output=%d bytes, limit=%d", len(out), segmentCompactionOutputLimit)
	}
	for _, b := range out {
		if b != 0 {
			t.Fatalf("unexpected byte in bounded output: %q", b)
		}
	}
}
