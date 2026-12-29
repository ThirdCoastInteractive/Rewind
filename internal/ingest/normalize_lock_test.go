package ingest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAcquireNormalizeLockOneOwner(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "video.normalize.lock")
	tmp := filepath.Join(dir, "video.normalize.tmp.mp4")
	held, err := acquireNormalizeLock(context.Background(), lock, tmp, time.Minute, 10*time.Millisecond)
	if err != nil || !held {
		t.Fatalf("first acquire held=%v err=%v", held, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	held, err = acquireNormalizeLock(ctx, lock, tmp, time.Minute, 10*time.Millisecond)
	if err == nil || held {
		t.Fatalf("cancelled waiter held=%v err=%v", held, err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	held, err = acquireNormalizeLock(context.Background(), lock, tmp, time.Minute, 10*time.Millisecond)
	if err != nil || !held {
		t.Fatalf("reacquire held=%v err=%v", held, err)
	}
}

func TestAcquireNormalizeLockWaitsForTheOtherRemux(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "video.normalize.lock")
	tmp := filepath.Join(dir, "video.normalize.tmp.mp4")
	if err := os.WriteFile(lock, []byte("owner"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = os.Remove(lock)
		close(done)
	}()
	held, err := acquireNormalizeLock(context.Background(), lock, tmp, time.Minute, 10*time.Millisecond)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if held {
		t.Fatal("waiter started a second remux")
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatal("waiter kept the lock")
	}
}

func TestFaststartUnknownWhileNormalizeTmpExists(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "video.mp4")
	if err := os.WriteFile(video, []byte("not a real mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, known := FaststartKnown(video); !known {
		t.Fatal("missing tmp should still be readable")
	}
	if err := os.WriteFile(video+".normalize.tmp.mp4", []byte("growing"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, known := FaststartKnown(video); known {
		t.Fatal("faststart scan ran while a normalize tmp exists")
	}
	files := DerivedAssetFiles(video, "video")
	if files["streams"].Status != "source" {
		t.Fatalf("streams=%s, want source", files["streams"].Status)
	}
	if err := os.WriteFile(filepath.Join(dir, "video.thumbnail.jpg"), []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	files = DerivedAssetFiles(video, "video")
	if files["thumbnail"].Status != "ready" {
		t.Fatalf("thumbnail=%s", files["thumbnail"].Status)
	}
}
