package ingest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

type coverageDB struct {
	sqls     []string
	args     [][]any
	dur      pgtype.Int4
	dirtyErr error
	coverage pgtype.Float8
}

func (f *coverageDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.sqls = append(f.sqls, sql)
	f.args = append(f.args, append([]any(nil), args...))
	if strings.Contains(sql, "channel_analyzer") && f.dirtyErr != nil {
		return pgconn.CommandTag{}, f.dirtyErr
	}
	return pgconn.CommandTag{}, nil
}

func (f *coverageDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (f *coverageDB) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if strings.Contains(sql, "episode_ready_eligible_at") {
		return ineligibleEpisodeRow{}
	}
	if strings.Contains(sql, "SELECT duration_seconds, transcript_coverage") {
		return coverageStateRow{duration: f.dur, coverage: f.coverage}
	}
	return coverageRow{v: f.dur}
}

type ineligibleEpisodeRow struct{}

func (ineligibleEpisodeRow) Scan(dest ...any) error {
	*dest[0].(*pgtype.UUID) = pgtype.UUID{}
	*dest[1].(*string) = ""
	*dest[2].(*string) = ""
	*dest[3].(**int32) = nil
	*dest[4].(*string) = ""
	*dest[5].(**string) = nil
	*dest[6].(*bool) = false
	*dest[7].(*pgtype.Timestamptz) = pgtype.Timestamptz{}
	return nil
}

type coverageStateRow struct {
	duration pgtype.Int4
	coverage pgtype.Float8
}

func (r coverageStateRow) Scan(dest ...any) error {
	dur, ok := dest[0].(**int32)
	if !ok {
		return fmt.Errorf("scan dest %T", dest[0])
	}
	if r.duration.Valid {
		v := r.duration.Int32
		*dur = &v
	} else {
		*dur = nil
	}
	cov, ok := dest[1].(*float32)
	if !ok {
		return fmt.Errorf("scan dest %T", dest[1])
	}
	switch {
	case !r.coverage.Valid:
		*cov = 0
	case math.IsNaN(r.coverage.Float64):
		*cov = float32(math.NaN())
	default:
		*cov = float32(r.coverage.Float64)
	}
	return nil
}

func (f *coverageDB) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }

type coverageRow struct{ v pgtype.Int4 }

func (r coverageRow) Scan(dest ...any) error {
	ptr, ok := dest[0].(**int32)
	if !ok {
		return fmt.Errorf("scan dest %T", dest[0])
	}
	if !r.v.Valid {
		*ptr = nil
		return nil
	}
	v := r.v.Int32
	*ptr = &v
	return nil
}

func coverageArgNear(got any, want float64) bool {
	cov, ok := got.(float32)
	return ok && math.Abs(float64(cov)-want) <= 1e-6
}

func TestRecordTranscriptCoverage(t *testing.T) {
	t.Parallel()

	var id pgtype.UUID
	if err := id.Scan("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"); err != nil {
		t.Fatal(err)
	}
	fake := &coverageDB{dur: pgtype.Int4{Int32: 100, Valid: true}}
	err := RecordTranscriptCoverage(context.Background(), db.New(fake), id, []captions.Cue{{Start: 0, End: 10, Text: "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.sqls) != 2 {
		t.Fatalf("sqls %q", fake.sqls)
	}
	if !strings.Contains(fake.sqls[0], "transcript_coverage") || !coverageArgNear(fake.args[0][1], 0.1) {
		t.Fatalf("coverage update %#v %q", fake.args[0], fake.sqls[0])
	}
	if !strings.Contains(fake.sqls[1], "channel_analyzer") || !strings.Contains(fake.sqls[1], "INTERVAL '1 minute'") {
		t.Fatalf("dirty update %q", fake.sqls[1])
	}

	missing := &coverageDB{
		dur:      pgtype.Int4{Int32: 100, Valid: true},
		dirtyErr: &pgconn.PgError{Code: "42P01", Message: `relation "channel_analyzer" does not exist`},
	}
	err = RecordTranscriptCoverage(context.Background(), db.New(missing), id, []captions.Cue{{Start: 0, End: 10, Text: "hello"}})
	if err != nil {
		t.Fatalf("undefined_table should be ignored, got %v", err)
	}
}

func TestUnchangedTranscriptRepairsCoverageOnlyWhenNeeded(t *testing.T) {
	var id pgtype.UUID
	_ = id.Scan("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	for _, tc := range []struct {
		name   string
		value  pgtype.Float8
		writes int
	}{
		{"current real precision", pgtype.Float8{Float64: float64(float32(0.1)), Valid: true}, 0},
		{"missing", pgtype.Float8{}, 2},
		{"unrecorded zero", pgtype.Float8{Valid: true}, 2},
		{"stale", pgtype.Float8{Float64: 0.4, Valid: true}, 2},
		{"invalid", pgtype.Float8{Float64: math.NaN(), Valid: true}, 2},
		{"out of range", pgtype.Float8{Float64: 2, Valid: true}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &coverageDB{dur: pgtype.Int4{Int32: 100, Valid: true}, coverage: tc.value}
			if err := refreshUnchangedTranscriptCoverage(context.Background(), db.New(fake), id, []captions.Cue{{Start: 0, End: 10, Text: "hello"}}); err != nil {
				t.Fatal(err)
			}
			if len(fake.sqls) != tc.writes {
				t.Fatalf("writes=%d want %d", len(fake.sqls), tc.writes)
			}
			if tc.writes > 0 && !coverageArgNear(fake.args[0][1], 0.1) {
				t.Fatalf("repair=%v", fake.args[0])
			}
		})
	}
}
