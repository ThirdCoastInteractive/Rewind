//go:build integration

package discard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const discardTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestDiscardGuardsAndHumanRestore(t *testing.T) {
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, discardTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "discard_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
	cfg, err := pgxpool.ParseConfig(discardTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE TABLE videos(id uuid PRIMARY KEY)`)
	if err != nil {
		t.Fatal(err)
	}
	_, file, _, _ := runtime.Caller(0)
	migration, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "db", "sql", "migrations", "00172_discards.sql"))
	if err != nil {
		t.Fatal(err)
	}
	up := strings.SplitN(string(migration), "-- +goose Down", 2)[0]
	if _, err := pool.Exec(ctx, up); err != nil {
		t.Fatalf("apply actual discard migration: %v", err)
	}
	svc := New(pool)
	source := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id) VALUES($1)`, source); err != nil {
		t.Fatal(err)
	}
	owner := "owner-one"
	add := func(it Item) uuid.UUID {
		t.Helper()
		tx, e := pool.Begin(ctx)
		if e != nil {
			t.Fatal(e)
		}
		id, e := svc.Create(ctx, tx, it)
		if e != nil {
			tx.Rollback(ctx)
			t.Fatal(e)
		}
		if e = tx.Commit(ctx); e != nil {
			t.Fatal(e)
		}
		return id
	}
	check := func(start, end int64, layout string) error {
		t.Helper()
		tx, e := pool.Begin(ctx)
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback(ctx)
		return svc.CheckAllowed(ctx, tx, owner, source, "segment", start, end, layout)
	}
	base := Item{Type: "segment", ItemIdentity: "seg-a", SourceVideoID: source, StartUS: 10_000_000, EndUS: 20_000_000, Reason: "bad pacing", OwnerID: owner, AuthorID: "human-1", AuthorName: "Editor", AuthorKind: Human}
	base.LayoutIdentity = "layout-metadata-on-segment"
	add(base)
	for name, sql := range map[string]string{
		"empty reason":            `INSERT INTO discards(item_type,source_video_id,reason,owner_id,author_id,author_name,author_kind) VALUES('moment',$1,'  ','o','a','A','human')`,
		"bad type":                `INSERT INTO discards(item_type,source_video_id,reason,owner_id,author_id,author_name,author_kind) VALUES('other',$1,'valid','o','a','A','human')`,
		"bad range":               `INSERT INTO discards(item_type,source_video_id,start_us,end_us,reason,owner_id,author_id,author_name,author_kind) VALUES('clip',$1,5,5,'valid','o','a','A','human')`,
		"negative start":          `INSERT INTO discards(item_type,source_video_id,start_us,end_us,reason,owner_id,author_id,author_name,author_kind) VALUES('clip',$1,-1,5,'valid','o','a','A','human')`,
		"missing layout identity": `INSERT INTO discards(item_type,source_video_id,reason,owner_id,author_id,author_name,author_kind) VALUES('layout',$1,'valid','o','a','A','human')`,
	} {
		if _, err := pool.Exec(ctx, sql, source); err == nil {
			t.Errorf("database accepted %s", name)
		}
	}
	if err := check(12_000_000, 14_000_000, ""); err == nil {
		t.Fatal("overlap allowed")
	} else {
		var refused *RefusalError
		if !errors.As(err, &refused) || refused.Record.Reason != "bad pacing" || refused.Record.AuthorName != "Editor" || refused.Record.CreatedAt.IsZero() {
			t.Fatalf("refusal details: %#v (%v)", refused, err)
		}
	}
	if err := check(20_000_000, 22_000_000, ""); err != nil {
		t.Fatalf("touching half-open boundary refused: %v", err)
	}
	if err := check(30_000_000, 31_000_000, base.LayoutIdentity); err != nil {
		t.Fatalf("segment layout metadata became a layout rejection: %v", err)
	}
	layoutID := CanonicalLayoutIdentity([]byte(`{"layout":"two_speakers"}`))
	layout := base
	layout.Type = "layout"
	layout.ItemIdentity = "layout-a"
	layout.StartUS = 0
	layout.EndUS = 0
	layout.LayoutIdentity = layoutID
	layout.Reason = "wrong framing"
	add(layout)
	if err := check(30_000_000, 31_000_000, layoutID); err == nil {
		t.Fatal("same layout allowed outside original range")
	}
	if err := check(30_000_000, 31_000_000, CanonicalLayoutIdentity([]byte(`{"layout":"single"}`))); err != nil {
		t.Fatalf("different layout refused: %v", err)
	}
	rows, e := svc.List(ctx, owner, source)
	if e != nil || len(rows) != 2 {
		t.Fatalf("list rows=%d err=%v", len(rows), e)
	}
	if rows[0].CreatedAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("bad created time: %v", rows[0].CreatedAt)
	}
	for _, record := range rows {
		tx, e := pool.Begin(ctx)
		if e != nil {
			t.Fatal(e)
		}
		e = svc.Restore(ctx, tx, record.ID, owner, Author{ID: "bot", Kind: Bot})
		tx.Rollback(ctx)
		if e == nil {
			t.Fatal("bot restored discard")
		}
	}
	var restoredID uuid.UUID
	for _, record := range rows {
		if record.Type == "segment" {
			restoredID = record.ID
		}
	}
	tx, e := pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	e = svc.Restore(ctx, tx, restoredID, owner, Author{ID: "human-2", Kind: Human})
	if e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	if err := check(12_000_000, 14_000_000, ""); err != nil {
		t.Fatalf("human restoration did not unblock: %v", err)
	}
	if err := check(30_000_000, 31_000_000, layoutID); err == nil {
		t.Fatal("layout discard was restored with the range discard")
	}
	rows, e = svc.List(ctx, owner, source)
	if e != nil {
		t.Fatal(e)
	}
	var restored bool
	for _, r := range rows {
		if r.ID == restoredID {
			restored = r.RestoredAt != nil && r.RestoredBy != nil && *r.RestoredBy == "human-2"
		}
	}
	if !restored {
		t.Fatal("human restoration audit missing")
	}

	// A checker that starts while a discard transaction owns the source lock
	// must wait, then observe the committed discard.
	concurrentSource := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id) VALUES($1)`, concurrentSource); err != nil {
		t.Fatal(err)
	}
	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.LockSource(ctx, writer, concurrentSource); err != nil {
		t.Fatal(err)
	}
	concurrent := base
	concurrent.SourceVideoID = concurrentSource
	concurrent.ItemIdentity = "concurrent"
	concurrent.LayoutIdentity = ""
	concurrent.Reason = "locked discard"
	if _, err := svc.Create(ctx, writer, concurrent); err != nil {
		t.Fatal(err)
	}
	reader, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		done <- svc.CheckAllowed(ctx, reader, owner, concurrentSource, "segment", concurrent.StartUS, concurrent.EndUS, "")
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("guard returned before discard commit: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		var refused *RefusalError
		if !errors.As(err, &refused) || refused.Record.Reason != "locked discard" {
			t.Fatalf("guard result after commit: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("guard remained blocked after source lock released")
	}
	if err := reader.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Fatal(err)
	}
}
