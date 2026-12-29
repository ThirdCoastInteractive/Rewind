package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func budgetFixture(t *testing.T) string {
	root := t.TempDir()
	t.Setenv("REWIND_STORAGE_TARGET_GB", "1")
	t.Setenv("DOWNLOADS_DIR", root)
	t.Setenv("SPOOL_DIR", filepath.Join(root, ".upload-spool"))
	t.Setenv("EXPORTS_DIR", t.TempDir())
	if err := os.Mkdir(os.Getenv("SPOOL_DIR"), 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestMediaBudgetCountsEachFileOnceAndReservesBeforeWrites(t *testing.T) {
	root := budgetFixture(t)
	for _, p := range []string{root, os.Getenv("SPOOL_DIR"), os.Getenv("EXPORTS_DIR")} {
		if err := os.WriteFile(filepath.Join(p, "media"), []byte("123"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := InspectMediaBudget(t.Context())
	if err != nil || b.Used != 9 || b.Remaining != 1<<30-9 {
		t.Fatalf("initial budget: %+v %v", b, err)
	}
	start := make(chan struct{})
	won := make(chan func(uint64), 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			release, err := ReserveMedia(t.Context(), 1<<29)
			if err == nil {
				won <- release
			} else if !errors.Is(err, ErrDiskLow) {
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(won)
	if len(won) != 1 {
		t.Fatalf("accepted %d conflicting writes", len(won))
	}
	for release := range won {
		release(0)
		release(0)
	}
	release, err := ReserveMedia(t.Context(), b.Remaining)
	if err != nil {
		t.Fatal(err)
	}
	defer release(0)
	if err := RunMediaWriter(t.Context(), func(context.Context) error { t.Fatal("over-budget export started"); return nil }); !errors.Is(err, ErrDiskLow) {
		t.Errorf("expected quota error, got %v", err)
	}
	for _, p := range []string{root, os.Getenv("SPOOL_DIR"), os.Getenv("EXPORTS_DIR")} {
		if raw, err := os.ReadFile(filepath.Join(p, "media")); err != nil || string(raw) != "123" {
			t.Fatalf("media modified: %v", err)
		}
	}
}

func TestMediaBudgetMissingDriveAndDisabled(t *testing.T) {
	root := budgetFixture(t)
	t.Setenv("DOWNLOADS_DIR", filepath.Join(root, "missing"))
	if _, err := ReserveMedia(t.Context(), 1024); !errors.Is(err, ErrDiskLow) {
		t.Fatal(err)
	}
	t.Setenv("REWIND_STORAGE_TARGET_GB", "0")
	if err := RunMediaWriter(t.Context(), func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REWIND_STORAGE_TARGET_GB", "invalid")
	if _, err := ReserveMedia(t.Context(), 1024); !errors.Is(err, ErrDiskLow) {
		t.Fatal(err)
	}
}

func TestMediaBudgetRescanDuringUpload(t *testing.T) {
	root := budgetFixture(t)
	release, err := ReserveMedia(t.Context(), 12)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "recording"), []byte("123"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = InspectMediaBudget(t.Context()); err != nil {
		t.Fatal(err)
	}
	release(3)
	release, err = ReserveMedia(t.Context(), 1<<30-3)
	if err != nil {
		t.Fatalf("charged uploaded data twice: %v", err)
	}
	release(0)
}

func TestMediaBudgetStopsGrowingWriter(t *testing.T) {
	budgetFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
	defer cancel()
	var release func(uint64)
	err := RunMediaWriter(ctx, func(c context.Context) error {
		var e error
		release, e = ReserveMedia(c, 1<<30)
		if e != nil {
			return e
		}
		<-c.Done()
		return c.Err()
	})
	if release != nil {
		release(0)
	}
	if !errors.Is(err, ErrDiskLow) {
		t.Fatalf("writer was not stopped at limit: %v", err)
	}
}
