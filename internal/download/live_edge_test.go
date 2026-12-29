package download

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

type busyLiveQueue struct {
	db.DBTX
	checked bool
}

func (b *busyLiveQueue) QueryRow(context.Context, string, ...any) pgx.Row {
	b.checked = true
	return b
}

func (b *busyLiveQueue) Scan(dest ...any) error {
	*dest[0].(*bool) = true
	return nil
}

func TestBusyLiveQueueDefersGapWithoutBlockingNextEdge(t *testing.T) {
	dir := t.TempDir()
	cursor := liveSliceCursor{QueuedUntil: 60, EdgeStart: 570, EdgeEnd: 600}
	if err := writeLiveState(dir, cursor); err != nil {
		t.Fatal(err)
	}
	queue := &busyLiveQueue{}
	job := &db.DownloadJob{VideoID: pgtype.UUID{Valid: true, Bytes: [16]byte{1}}}
	if err := tickLiveSlices(context.Background(), db.New(queue), job, dir, 620); err != nil {
		t.Fatal(err)
	}
	after := readLiveState(dir)
	if !queue.checked || after != cursor {
		t.Fatalf("queue checked=%t cursor=%+v", queue.checked, after)
	}
	start, end, priority, _, ok := after.next(630)
	if !ok || priority != LiveSlicePriority || start != 600 || end != 630 {
		t.Fatalf("next edge %v %v %v", start, end, priority)
	}
}

func TestLatestWindowPreemptsBackfillAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	cursor := liveSliceCursor{QueuedUntil: 60}
	seen := map[int]bool{}
	for tick := 0; tick < 30; tick++ {
		through := float64(600)
		if tick > 1 {
			through = 631
		}
		start, end, priority, next, ok := cursor.next(through)
		if !ok {
			break
		}
		if tick == 0 && (start != 570 || end != 600 || priority != 5) {
			t.Fatalf("initial edge %v %v %v", start, end, priority)
		}
		if tick == 1 && (start != 60 || end != 180 || priority != 6) {
			t.Fatalf("backfill %v %v %v", start, end, priority)
		}
		if tick == 2 && (start != 600 || end != 630 || priority != 5) {
			t.Fatalf("continued edge %v %v %v", start, end, priority)
		}
		for n := int(start); n < int(end); n++ {
			if seen[n] {
				t.Fatalf("duplicate %d", n)
			}
			seen[n] = true
		}
		if err := writeLiveState(dir, next); err != nil {
			t.Fatal(err)
		}
		cursor = readLiveState(dir)
	}
	if len(seen) != 570 || cursor != (liveSliceCursor{QueuedUntil: 630}) {
		t.Fatalf("incomplete coverage %d %+v", len(seen), cursor)
	}
}
