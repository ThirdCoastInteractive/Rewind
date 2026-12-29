package db

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type rowOnlyFixture struct {
	sql  string
	args []any
	row  pgx.Row
}

func (f *rowOnlyFixture) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	f.sql, f.args = sql, args
	return f.row
}

type incompatibleFixture struct{}

func (incompatibleFixture) QueryRow(string) { panic("incompatible method called") }

func TestAdaptUnavailableOperationsReturnErrors(t *testing.T) {
	ctx := context.Background()
	for _, handle := range []any{nil, (*pgxpool.Pool)(nil), (*rowOnlyFixture)(nil), incompatibleFixture{}, &rowOnlyFixture{}} {
		q := Adapt(handle).db
		if _, err := q.Exec(ctx, ""); err == nil {
			t.Errorf("%T Exec succeeded", handle)
		}
		if _, err := q.Query(ctx, ""); err == nil {
			t.Errorf("%T Query succeeded", handle)
		}
		if err := q.QueryRow(ctx, "").Scan(); err == nil {
			t.Errorf("%T QueryRow succeeded", handle)
		}
		if err := q.SendBatch(ctx, &pgx.Batch{}).Close(); err == nil {
			t.Errorf("%T batch succeeded", handle)
		}
	}
}

func TestAdaptNarrowQueryPreservesArgumentsAndError(t *testing.T) {
	want := errors.New("fixture")
	f := &rowOnlyFixture{row: errRow{err: want}}
	err := Adapt(f).db.QueryRow(context.Background(), "select $1,$2", nil, 7).Scan()
	if !errors.Is(err, want) || f.sql != "select $1,$2" || len(f.args) != 2 || f.args[0] != nil || f.args[1] != 7 {
		t.Fatalf("args=%v err=%v", f.args, err)
	}
	pool := &pgxpool.Pool{}
	if Adapt(pool).db != pool {
		t.Fatal("full DBTX unnecessarily wrapped")
	}
}
