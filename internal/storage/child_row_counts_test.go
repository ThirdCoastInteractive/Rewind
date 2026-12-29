package storage

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type childCountDB struct {
	pgx.Rows
	refs       [][2]string
	counts     []int64
	queryErr   error
	countErr   error
	queries    int
	countCalls int
	countSQL   []string
}

func (db *childCountDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	db.queries++
	if db.queryErr != nil {
		return nil, db.queryErr
	}
	return &childCountRefs{refs: db.refs}, nil
}

func (db *childCountDB) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	db.countSQL = append(db.countSQL, query)
	index := db.countCalls
	db.countCalls++
	var count int64
	if index < len(db.counts) {
		count = db.counts[index]
	}
	return childCountRow{count: count, err: db.countErr}
}

func (*childCountDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

type childCountRefs struct {
	pgx.Rows
	refs  [][2]string
	index int
}

func (rows *childCountRefs) Next() bool { return rows.index < len(rows.refs) }

func (rows *childCountRefs) Scan(dest ...any) error {
	ref := rows.refs[rows.index]
	rows.index++
	for i := 0; i < 2; i++ {
		val := ref[i]
		switch target := dest[i].(type) {
		case *string:
			*target = val
		case **string:
			v := val
			*target = &v
		}
	}
	return nil
}

func (*childCountRefs) Err() error { return nil }
func (*childCountRefs) Close()     {}

type childCountRow struct {
	count int64
	err   error
}

func (row childCountRow) Scan(dest ...any) error {
	if row.err != nil {
		return row.err
	}
	*dest[0].(*int64) = row.count
	return nil
}

func TestChildRowCountsPreservesZeroAndAggregatesTableCounts(t *testing.T) {
	db := &childCountDB{
		refs: [][2]string{
			{"video_comments", "video_id"},
			{"video_comments", "source_video_id"},
			{"markers", "video_id"},
			{"video_revisions", "video_id"},
		},
		counts: []int64{2, 5, 3, 0},
	}
	counts, err := childRowCounts(context.Background(), db, []uuid.UUID{uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	if counts["video_comments"] != 7 {
		t.Fatalf("video_comments count = %v, want 7", counts)
	}
	if counts["markers"] != 3 {
		t.Fatalf("markers count = %v, want 3", counts)
	}
	if _, ok := counts["video_revisions"]; ok {
		t.Fatalf("zero-count table is present in map: %v", counts)
	}
	if db.countCalls != 4 {
		t.Fatalf("count calls = %d, want 4", db.countCalls)
	}
	for _, query := range db.countSQL {
		if !strings.Contains(query, "SELECT count(*)") || strings.Contains(strings.ToUpper(query), "GROUP BY") {
			t.Fatalf("count query is not scalar: %s", query)
		}
	}
}

func TestChildRowCountsEmptyIDsDoNotQuery(t *testing.T) {
	db := &childCountDB{}
	counts, err := childRowCounts(context.Background(), db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 0 || db.queries != 0 || db.countCalls != 0 {
		t.Fatalf("empty IDs returned %v after %d queries and %d counts", counts, db.queries, db.countCalls)
	}
}

func TestChildRowCountsPropagatesCountErrors(t *testing.T) {
	wantErr := errors.New("count failed")
	db := &childCountDB{refs: [][2]string{{"video_comments", "video_id"}}, countErr: wantErr}
	_, err := childRowCounts(context.Background(), db, []uuid.UUID{uuid.New()})
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want wrapped count error", err)
	}
}

type purgePolicyDB struct {
	childCountDB
	executed []string
}

func (db *purgePolicyDB) Exec(_ context.Context, query string, _ ...any) (pgconn.CommandTag, error) {
	db.executed = append(db.executed, query)
	return pgconn.CommandTag{}, nil
}

func TestPurgeHandlesNewVideoReferencesBeforeDeletingVideo(t *testing.T) {
	db := &purgePolicyDB{childCountDB: childCountDB{refs: [][2]string{
		{"discards", "source_video_id"},
		{"extension_marks", "video_id"},
		{"speaker_match_proposals", "video_id"},
		{"speaker_match_rejections", "video_id"},
		{"video_hidden_speakers", "video_id"},
		{"video_shows", "video_id"},
	}}}
	if err := deleteVideoRow(context.Background(), db, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if len(db.executed) != 2 || db.executed[0] != `DELETE FROM "discards" WHERE "source_video_id"=$1` || !strings.Contains(db.executed[1], `DELETE FROM videos WHERE id=$1`) {
		t.Fatalf("discard cleanup must precede video deletion; cascades stay database-owned: %v", db.executed)
	}
}

func TestPurgeStillRefusesUnknownVideoReferences(t *testing.T) {
	db := &purgePolicyDB{childCountDB: childCountDB{refs: [][2]string{{"unknown_video_reference", "video_id"}}}}
	if err := deleteVideoRow(context.Background(), db, uuid.New()); err == nil || !strings.Contains(err.Error(), "no deletion policy") {
		t.Fatalf("unrecognized reference should stop deletion: %v", err)
	}
	if len(db.executed) != 0 {
		t.Fatalf("unknown references triggered deletion: %v", db.executed)
	}
}
