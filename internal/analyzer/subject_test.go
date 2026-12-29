package analyzer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCreatorChannelIDsSQLOmitsVideoTables(t *testing.T) {
	sql := mustNamedQuery(t, "CreatorChannelIDs")
	if strings.Contains(sql, "video_comments") || strings.Contains(sql, "video_transcripts") {
		t.Fatalf("creator scope must not scan comments or transcripts: %s", sql)
	}
	if strings.Contains(strings.ToLower(sql), "video") {
		t.Fatalf("creator scope must not mention video tables: %s", sql)
	}
	if !strings.Contains(sql, "FROM channels") || !strings.Contains(sql, "creator_id IS NOT NULL") {
		t.Fatalf("unexpected creator SQL: %s", sql)
	}
}

func TestCreatorChannelIDsIncludesOriginalWhenCreatorMissing(t *testing.T) {
	channel := mustAnalyzerUUID(t, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	var queried string
	q := queryFunc(func(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
		queried = sql
		if len(args) != 1 {
			t.Fatalf("args %d", len(args))
		}
		return &subjectRows{}, nil
	})
	got, err := CreatorChannelIDs(context.Background(), q, channel)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(queried, "name: CreatorChannelIDs") {
		t.Fatalf("query %q", queried)
	}
	if len(got) != 1 || got[0].Bytes != channel.Bytes {
		t.Fatalf("got %+v", got)
	}
}

func TestCreatorChannelIDsKeepsOriginalAmongSiblings(t *testing.T) {
	channel := mustAnalyzerUUID(t, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	sibling := mustAnalyzerUUID(t, "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
	q := queryFunc(func(context.Context, string, ...any) (pgx.Rows, error) {
		return &subjectRows{vals: [][]any{{sibling}}}, nil
	})
	got, err := CreatorChannelIDs(context.Background(), q, channel)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Bytes != channel.Bytes || got[1].Bytes != sibling.Bytes {
		t.Fatalf("got %+v", got)
	}
}

func TestCreatorChannelIDsInvalidDoesNotQuery(t *testing.T) {
	q := queryFunc(func(context.Context, string, ...any) (pgx.Rows, error) {
		t.Fatal("queried invalid channel")
		return nil, nil
	})
	got, err := CreatorChannelIDs(context.Background(), q, pgtype.UUID{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Valid {
		t.Fatalf("got %+v", got)
	}
}

func TestWindowsForVideosSQL(t *testing.T) {
	sql := mustNamedQuery(t, "WindowsForVideos")
	if strings.Contains(sql, "video_comments") || strings.Contains(sql, "video_transcripts") {
		t.Fatalf("chapter load must not scan comments or transcripts: %s", sql)
	}
	if strings.Contains(sql, "start_sec") || !strings.Contains(sql, "start_ts") {
		t.Fatal("chapter start column is start_ts")
	}
	if !strings.Contains(sql, "context_windows") || !strings.Contains(sql, "ANY($1") {
		t.Fatalf("expected bounded context_windows read: %s", sql)
	}
}

func TestWindowsForVideosEmptyDoesNotQuery(t *testing.T) {
	q := queryFunc(func(context.Context, string, ...any) (pgx.Rows, error) {
		t.Fatal("queried with no ids")
		return nil, nil
	})
	got, err := WindowsForVideos(context.Background(), q, nil)
	if err != nil || got != nil {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestWindowsForVideosGroupsAndCaps(t *testing.T) {
	a := mustAnalyzerUUID(t, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	b := mustAnalyzerUUID(t, "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
	var n int
	q := queryFunc(func(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
		if !strings.Contains(sql, "name: WindowsForVideos") {
			t.Fatalf("sql %q", sql)
		}
		ids, ok := args[0].([]pgtype.UUID)
		if !ok {
			t.Fatalf("arg %T", args[0])
		}
		n = len(ids)
		return &subjectRows{vals: [][]any{
			{a, "Alpha", "Intro", "hello", 0.0},
			{a, "Alpha", "Middle", "", 65.0},
			{b, "Beta", "Later", "bye", 120.5},
		}}, nil
	})
	ids := make([]pgtype.UUID, 30)
	for i := range ids {
		ids[i] = a
	}
	ids[0] = a
	got, err := WindowsForVideos(context.Background(), q, ids)
	if err != nil {
		t.Fatal(err)
	}
	if n != maxChapterVideos {
		t.Fatalf("queried %d ids", n)
	}
	if len(got) != 2 || got[0].VideoTitle != "Alpha" || len(got[0].Chapters) != 2 || got[0].Chapters[1].Start != 65 {
		t.Fatalf("alpha %+v", got)
	}
	if got[1].VideoID == "" || got[1].Chapters[0].Title != "Later" || got[1].Chapters[0].Summary != "bye" {
		t.Fatalf("beta %+v", got[1])
	}
}

func TestWindowsForVideosQueryError(t *testing.T) {
	id := mustAnalyzerUUID(t, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	q := queryFunc(func(context.Context, string, ...any) (pgx.Rows, error) {
		return nil, errors.New("db down")
	})
	if _, err := WindowsForVideos(context.Background(), q, []pgtype.UUID{id}); err == nil {
		t.Fatal("expected error")
	}
}

func TestCapIDs(t *testing.T) {
	if capIDs(nil) != nil {
		t.Fatal("nil")
	}
	ids := make([]string, 40)
	for i := range ids {
		ids[i] = fmt.Sprintf("id-%02d", i)
	}
	ids = append([]string{"", "  ", ids[0]}, ids...)
	got := capIDs(ids)
	if len(got) != 25 {
		t.Fatalf("len %d", len(got))
	}
	if got[0] != "id-00" || got[24] != "id-24" {
		t.Fatalf("bounds %q %q", got[0], got[24])
	}
	for _, id := range got {
		if id == "id-25" || id == "id-39" {
			t.Fatalf("past cap: %q", id)
		}
	}
	dups := capIDs([]string{"a", "a", " b ", "b", "c"})
	if len(dups) != 3 || dups[0] != "a" || dups[1] != "b" || dups[2] != "c" {
		t.Fatalf("dups %v", dups)
	}
	if len(CapIDs(ids)) != 25 {
		t.Fatal("CapIDs")
	}
}

type queryFunc func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)

func (f queryFunc) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return f(ctx, sql, args...)
}

type subjectRows struct {
	vals [][]any
	i    int
}

func (r *subjectRows) Close()                                       {}
func (r *subjectRows) Err() error                                   { return nil }
func (r *subjectRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *subjectRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *subjectRows) Next() bool {
	if r.i >= len(r.vals) {
		return false
	}
	r.i++
	return true
}
func (r *subjectRows) Scan(dest ...any) error {
	row := r.vals[r.i-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan %d dests, %d vals", len(dest), len(row))
	}
	for i, d := range dest {
		switch p := d.(type) {
		case *pgtype.UUID:
			*p = row[i].(pgtype.UUID)
		case *string:
			*p = row[i].(string)
		case *float64:
			*p = row[i].(float64)
		default:
			return fmt.Errorf("unsupported %T", d)
		}
	}
	return nil
}
func (r *subjectRows) Values() ([]any, error) { return nil, nil }
func (r *subjectRows) RawValues() [][]byte    { return nil }
func (r *subjectRows) Conn() *pgx.Conn        { return nil }

func mustNamedQuery(t *testing.T, name string) string {
	t.Helper()
	sql, err := db.NamedQuery(name)
	if err != nil {
		t.Fatal(err)
	}
	return sql
}

func mustAnalyzerUUID(t *testing.T, s string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(s); err != nil {
		t.Fatal(err)
	}
	return id
}
