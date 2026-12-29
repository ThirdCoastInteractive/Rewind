package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestIsUndefinedTable(t *testing.T) {
	t.Parallel()

	if !isUndefinedTable(&pgconn.PgError{Code: "42P01"}) {
		t.Fatal("42P01 should be undefined_table")
	}
	wrapped := fmt.Errorf("update channel analyzer: %w", &pgconn.PgError{Code: "42P01", Message: `relation "channel_analyzer" does not exist`})
	if !isUndefinedTable(wrapped) {
		t.Fatal("wrapped 42P01 should be undefined_table")
	}
	if isUndefinedTable(&pgconn.PgError{Code: "42703"}) {
		t.Fatal("undefined_column is not undefined_table")
	}
	if isUndefinedTable(errors.New("boom")) || isUndefinedTable(nil) {
		t.Fatal("non-postgres errors are not undefined_table")
	}
}

type coverageFakeDB struct {
	sqls      []string
	args      [][]any
	dur       pgtype.Int4
	rowErr    error
	dirtyErr  error
	updateErr error
}

func (f *coverageFakeDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.sqls = append(f.sqls, sql)
	f.args = append(f.args, append([]any(nil), args...))
	if strings.Contains(sql, "transcript_coverage") && f.updateErr != nil {
		return pgconn.CommandTag{}, f.updateErr
	}
	if strings.Contains(sql, "channel_analyzer") && f.dirtyErr != nil {
		return pgconn.CommandTag{}, f.dirtyErr
	}
	return pgconn.CommandTag{}, nil
}

func (f *coverageFakeDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (f *coverageFakeDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return coverageFakeRow{v: f.dur, err: f.rowErr}
}

func (f *coverageFakeDB) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults {
	return nil
}

type coverageFakeRow struct {
	v   pgtype.Int4
	err error
}

func (r coverageFakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return fmt.Errorf("scan dest %d", len(dest))
	}
	switch ptr := dest[0].(type) {
	case *pgtype.Int4:
		*ptr = r.v
	case **int32:
		if !r.v.Valid {
			*ptr = nil
			return nil
		}
		n := r.v.Int32
		*ptr = &n
	default:
		return fmt.Errorf("scan dest %T", dest[0])
	}
	return nil
}

func TestSetVideoTranscriptCoverageAndUndefinedTable(t *testing.T) {
	t.Parallel()

	var id pgtype.UUID
	if err := id.Scan("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	fake := &coverageFakeDB{
		dur:      pgtype.Int4{Int32: 100, Valid: true},
		dirtyErr: &pgconn.PgError{Code: "42P01", Message: `relation "channel_analyzer" does not exist`},
	}
	q := New(fake)
	got, err := q.VideoDurationSeconds(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got != 100 {
		t.Fatalf("duration %d", got)
	}
	if err := q.SetVideoTranscriptCoverage(context.Background(), id, 0.1); err != nil {
		t.Fatal(err)
	}
	if err := q.MarkChannelAnalyzerDirty(context.Background(), id); err != nil {
		t.Fatalf("undefined_table should be ignored, got %v", err)
	}
	if len(fake.sqls) != 2 {
		t.Fatalf("sqls %q", fake.sqls)
	}
	if !strings.Contains(fake.sqls[0], "UPDATE videos SET transcript_coverage = $2, updated_at = NOW() WHERE id = $1") {
		t.Fatalf("coverage sql %q", fake.sqls[0])
	}
	gotCoverage, ok := fake.args[0][1].(float32)
	if !ok || gotCoverage != float32(0.1) {
		t.Fatalf("coverage arg %#v", fake.args[0])
	}
	if !strings.Contains(fake.sqls[1], "UPDATE channel_analyzer SET dirty_at = NOW()") {
		t.Fatalf("dirty sql %q", fake.sqls[1])
	}

	other := &coverageFakeDB{dirtyErr: &pgconn.PgError{Code: "42703"}}
	if err := New(other).MarkChannelAnalyzerDirty(context.Background(), id); err == nil {
		t.Fatal("undefined_column should not be ignored")
	}
	missing := &coverageFakeDB{rowErr: pgx.ErrNoRows}
	got, err = New(missing).VideoDurationSeconds(context.Background(), id)
	if err != nil || got != 0 {
		t.Fatalf("missing video duration %d err %v", got, err)
	}
}
