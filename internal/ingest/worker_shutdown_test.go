package ingest

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"os"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
	"time"
)

type shutdownDB struct {
	coverageDB
	active  bool
	bounded bool
}

func (f *shutdownDB) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	f.active = ctx.Err() == nil
	deadline, ok := ctx.Deadline()
	f.bounded = ok && time.Until(deadline) > 0 && time.Until(deadline) <= 5*time.Second
	return pgconn.NewCommandTag("UPDATE 1"), ctx.Err()
}
func TestInterruptedAssetUsesFreshBoundedCleanupContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fake := &shutdownDB{}
	requeueInterruptedAsset(ctx, db.New(fake), &db.DequeueIngestJobRow{})
	if !fake.active || !fake.bounded {
		t.Fatalf("cleanup active=%v bounded=%v", fake.active, fake.bounded)
	}
}

func TestInterruptedAssetClaimOwnershipIntegration(t *testing.T) {
	dsn := os.Getenv("ASSET_SHUTDOWN_TEST_DSN")
	if dsn == "" {
		t.Skip("ASSET_SHUTDOWN_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, `CREATE TEMP TABLE ingest_jobs (id uuid, status text, attempts integer, started_at timestamptz, finished_at timestamptz, last_error text, updated_at timestamptz)`)
	if err != nil {
		t.Fatal(err)
	}
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	oldClaim := pgtype.Timestamptz{Time: time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond), Valid: true}
	newClaim := pgtype.Timestamptz{Time: time.Now().UTC().Truncate(time.Microsecond), Valid: true}
	_, err = tx.Exec(ctx, `INSERT INTO ingest_jobs VALUES ($1,'processing',4,$2,NULL,NULL,NOW())`, id, newClaim)
	if err != nil {
		t.Fatal(err)
	}
	q := db.New(tx)
	n, err := q.RequeueInterruptedAssetJob(ctx, &db.RequeueInterruptedAssetJobParams{ID: id, ClaimStartedAt: oldClaim})
	if err != nil || n != 0 {
		t.Fatalf("old owner released replacement: n=%d err=%v", n, err)
	}
	n, err = q.RequeueInterruptedAssetJob(ctx, &db.RequeueInterruptedAssetJobParams{ID: id, ClaimStartedAt: newClaim})
	if err != nil || n != 1 {
		t.Fatalf("current claim release: n=%d err=%v", n, err)
	}
	var status string
	var attempts int
	if err = tx.QueryRow(ctx, `SELECT status,attempts FROM ingest_jobs WHERE id=$1`, id).Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	if status != "queued" || attempts != 3 {
		t.Fatalf("status=%s attempts=%d", status, attempts)
	}
	n, err = q.RequeueInterruptedAssetJob(ctx, &db.RequeueInterruptedAssetJobParams{ID: id, ClaimStartedAt: newClaim})
	if err != nil || n != 0 {
		t.Fatalf("duplicate release refunded another attempt: n=%d err=%v", n, err)
	}
}
