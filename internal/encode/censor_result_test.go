package encode

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestCensorStatusRules(t *testing.T) {
	on := func() censor.Options {
		o := censor.Options{Enabled: true, Mode: "tone", PadMS: 60, ToneHz: 1000}
		o.Normalize()
		return o
	}
	cases := []struct {
		name string
		job  *censorJob
		want string
	}{
		{name: "nil", job: nil, want: "disabled"},
		{name: "off", job: &censorJob{}, want: "disabled"},
		{
			name: "aligned",
			job: &censorJob{opt: on(), result: CensorResult{
				WordsFlagged: 2, WordsAligned: 2,
			}},
			want: "ok",
		},
		{
			name: "failed word",
			job: &censorJob{opt: on(), result: CensorResult{
				WordsFlagged: 1,
				FailedWords:  []FailedWord{{Word: "fuck", ExportTime: 10, VideoID: "vid", SourceTime: 10}},
			}},
			want: "failed",
		},
		{
			name: "failed flag",
			job:  &censorJob{opt: on(), failed: true},
			want: "failed",
		},
		{
			name: "failed beats aligned",
			job: &censorJob{opt: on(), failed: true, result: CensorResult{
				WordsFlagged: 1, WordsAligned: 1,
			}},
			want: "failed",
		},
		{
			name: "gap words",
			job: &censorJob{opt: on(), result: CensorResult{
				WordsFlagged: 1, WordsAligned: 1, FallbackWords: []string{"fuck"},
			}},
			want: "incomplete",
		},
		{
			name: "short alignment",
			job: &censorJob{opt: on(), result: CensorResult{
				WordsFlagged: 20, WordsAligned: 18,
			}},
			want: "incomplete",
		},
		{
			name: "failed beats gap",
			job: &censorJob{opt: on(), failed: true, result: CensorResult{
				WordsFlagged: 1, FallbackWords: []string{"fuck"},
			}},
			want: "failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := censorResultOf(tc.job)
			if got.Status != tc.want {
				t.Fatalf("status %q result %#v", got.Status, got)
			}
			if got.FailedWords == nil || got.Spans == nil {
				t.Fatalf("nil slices %#v", got)
			}
			if tc.want == "disabled" {
				return
			}
			if !got.Enabled || got.Mode != "tone" || got.PadMS != 60 {
				t.Fatalf("options %#v", got)
			}
		})
	}
}

func TestSaveCensorResultUpdatesJSON(t *testing.T) {
	exec := &censorExec{}
	q := db.New(exec)
	if err := SaveCensorResult(context.Background(), nil, pgtype.UUID{Valid: true}, CensorResult{}); err != nil {
		t.Fatal(err)
	}
	if err := SaveCensorResult(context.Background(), q, pgtype.UUID{}, CensorResult{}); err != nil {
		t.Fatal(err)
	}
	if exec.sql != "" {
		t.Fatalf("wrote without an id: %s", exec.sql)
	}
	id := pgtype.UUID{Bytes: [16]byte{9}, Valid: true}
	res := CensorResult{
		Enabled: true, Mode: "tone", PadMS: 60,
		WordsFlagged: 1, WordsAligned: 1, Status: "ok",
		Spans: []CensorSpan{{Word: "fuck", Start: 9.94, End: 10.46}},
	}
	if err := SaveCensorResult(context.Background(), q, id, res); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(exec.sql, "UPDATE stitch_jobs") || !strings.Contains(exec.sql, "censor_result") {
		t.Fatalf("sql %s", exec.sql)
	}
	if len(exec.args) != 2 {
		t.Fatalf("args %#v", exec.args)
	}
	raw, ok := exec.args[1].([]byte)
	if !ok {
		t.Fatalf("payload %T", exec.args[1])
	}
	if strings.Contains(string(raw), "fallback") || strings.Contains(string(raw), "kind") || strings.Contains(string(raw), "null") {
		t.Fatalf("payload %s", raw)
	}
	if !strings.Contains(string(raw), `"failed_words":[]`) || !strings.Contains(string(raw), `"spans":[`) {
		t.Fatalf("payload %s", raw)
	}
	var got CensorResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || got.Status != "ok" || got.Mode != "tone" || got.PadMS != 60 || got.WordsAligned != 1 || len(got.Spans) != 1 || got.Spans[0].Word != "fuck" {
		t.Fatalf("%#v", got)
	}
	if got.FailedWords == nil {
		t.Fatal("null failed words")
	}
	empty := &censorExec{}
	if err := SaveCensorResult(context.Background(), db.New(empty), id, CensorResult{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(empty.args[1].([]byte)), `"failed_words":[]`) || !strings.Contains(string(empty.args[1].([]byte)), `"spans":[]`) {
		t.Fatalf("empty payload %s", empty.args[1])
	}
	missing := db.New(nil)
	if err := SaveCensorResult(context.Background(), missing, id, res); err == nil || !strings.Contains(err.Error(), "database handle") {
		t.Fatal(err)
	}
}

type censorExec struct {
	sql  string
	args []any
}

func (e *censorExec) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	e.sql = sql
	e.args = append([]any(nil), args...)
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (e *censorExec) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("no query")
}

func (e *censorExec) QueryRow(context.Context, string, ...any) pgx.Row {
	return censorNoRow{}
}

func (e *censorExec) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults {
	return nil
}

type censorNoRow struct{}

func (censorNoRow) Scan(...any) error { return errors.New("no row") }
