package wiki

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestArchiveRevisionSummaryRoundTrip(t *testing.T) {
	for _, previous := range []string{StatusStub, StatusThin, StatusReal} {
		summary := archiveRevisionSummary("duplicate", previous)
		if !strings.HasPrefix(summary, "Deleted: duplicate") {
			t.Fatal(summary)
		}
		if got := RestoreStatus("", summary); got != previous {
			t.Fatalf("summary %q restored %s", summary, got)
		}
	}
	if got := archiveRevisionSummary(" ", StatusArchived); got != "Deleted" {
		t.Fatal(got)
	}
}

func TestRestoreStatus(t *testing.T) {
	cases := []struct {
		body, summary, want string
	}{
		{body: "", summary: "Deleted", want: StatusStub},
		{body: "  ", summary: "Deleted: duplicate", want: StatusStub},
		{body: "hello", summary: "Deleted: duplicate", want: StatusThin},
		{body: "hello", summary: "", want: StatusThin},
		{body: "", summary: "Deleted previous status: real", want: StatusReal},
		{body: "hello", summary: "previous status: stub", want: StatusStub},
		{body: "", summary: "Previous Status: Thin", want: StatusThin},
		{body: "hello", summary: "status was: real", want: StatusReal},
		{body: "hello", summary: "previous status: archived", want: StatusThin},
		{body: "hello", summary: "previous status: really", want: StatusThin},
		{body: "", summary: "Archived 1 page", want: StatusStub},
	}
	for _, tc := range cases {
		if got := RestoreStatus(tc.body, tc.summary); got != tc.want {
			t.Fatalf("body=%q summary=%q got %s want %s", tc.body, tc.summary, got, tc.want)
		}
	}
}

func TestRestoreGuardsNeedNoDatabase(t *testing.T) {
	ctx := context.Background()
	s := &Store{}
	if _, err := s.Restore(ctx, "nope", "x", true, Actor{}); err == nil || !strings.Contains(err.Error(), "unknown tree") {
		t.Fatal(err)
	}
	if _, err := s.Restore(ctx, TreeTopic, " ", true, Actor{}); err == nil || !strings.Contains(err.Error(), "slug") {
		t.Fatal(err)
	}
	if _, err := s.Restore(ctx, TreeTopic, "x", false, Actor{}); err == nil || !strings.Contains(err.Error(), "actor") {
		t.Fatal(err)
	}
	if _, err := s.Restore(ctx, TreeTopic, "x", true, Actor{}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatal(err)
	}
}

func TestRestoreSQLDoesNotDropTombstones(t *testing.T) {
	tombstone := mustNamedQuery(t, "RestoreTombstone")
	lastSummary := mustNamedQuery(t, "RestoreLastSummary")
	revision := mustNamedQuery(t, "RestoreRevision")
	update := mustNamedQuery(t, "RestoreUpdate")
	if !strings.Contains(tombstone, "topic_tombstones") {
		t.Fatal(tombstone)
	}
	reads := strings.ToLower(tombstone + restorePageSQL + restorePageLockSQL + lastSummary + revision)
	if strings.Contains(reads, "delete") || strings.Contains(reads, "drop") {
		t.Fatal(reads)
	}
	upd := strings.ToLower(update)
	if strings.Contains(upd, "topic_tombstones") || strings.Contains(upd, "delete") || strings.Contains(upd, "drop") {
		t.Fatal(update)
	}
	if !strings.Contains(update, "status") || !strings.Contains(update, "archived") {
		t.Fatal(update)
	}
}

func TestReadRestore(t *testing.T) {
	ctx := context.Background()
	tenant := pgtype.UUID{Valid: true}

	t.Run("missing", func(t *testing.T) {
		q := &scriptQuery{scans: []scanFn{func(dest ...any) error { return pgx.ErrNoRows }}}
		_, err := readRestore(ctx, q, tenant, TreeTopic, "gone", false)
		if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "not found") {
			t.Fatal(err)
		}
		if writes(q.sqls) {
			t.Fatal(q.sqls)
		}
	})

	t.Run("not archived", func(t *testing.T) {
		q := &scriptQuery{scans: []scanFn{scanPage("Title", StatusReal, "body", 3)}}
		_, err := readRestore(ctx, q, tenant, TreeTopic, "live", false)
		if err == nil || !strings.Contains(err.Error(), "not archived") {
			t.Fatal(err)
		}
		if len(q.sqls) != 1 || writes(q.sqls) {
			t.Fatalf("%v", q.sqls)
		}
	})

	t.Run("tombstoned", func(t *testing.T) {
		q := &scriptQuery{scans: []scanFn{
			scanPage("Title", StatusArchived, "body", 4),
			scanInt(1),
		}}
		_, err := readRestore(ctx, q, tenant, TreeTopic, "old", true)
		if err == nil || !strings.Contains(err.Error(), "tombstoned") {
			t.Fatal(err)
		}
		if len(q.sqls) != 2 || !strings.Contains(q.sqls[1], "topic_tombstones") || !strings.Contains(q.sqls[0], "FOR UPDATE") {
			t.Fatalf("%v", q.sqls)
		}
		if writes(q.sqls) {
			t.Fatal(q.sqls)
		}
	})

	t.Run("creator ignores tombstones", func(t *testing.T) {
		q := &scriptQuery{scans: []scanFn{
			scanPage("Show", StatusArchived, "", 2),
			scanString("previous status: real"),
		}}
		got, err := readRestore(ctx, q, tenant, TreeCreator, "show", false)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != StatusReal || got.CurrentStatus != StatusArchived || got.Revision != 2 {
			t.Fatalf("%+v", got)
		}
		for _, sqlText := range q.sqls {
			if strings.Contains(sqlText, "topic_tombstones") {
				t.Fatal(sqlText)
			}
		}
	})

	t.Run("fallback", func(t *testing.T) {
		q := &scriptQuery{scans: []scanFn{
			scanPage("Topic", StatusArchived, "notes", 8),
			func(dest ...any) error { return pgx.ErrNoRows },
			scanString("Deleted"),
		}}
		got, err := readRestore(ctx, q, tenant, TreeTopic, "topic", false)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != StatusThin || got.CurrentStatus != StatusArchived {
			t.Fatalf("%+v", got)
		}
		empty := &scriptQuery{scans: []scanFn{
			scanPage("Topic", StatusArchived, "  ", 8),
			func(dest ...any) error { return pgx.ErrNoRows },
			scanString("Deleted"),
		}}
		got, err = readRestore(ctx, empty, tenant, TreeTopic, "topic", false)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != StatusStub {
			t.Fatalf("%+v", got)
		}
	})
}

type scanFn func(dest ...any) error

type scriptQuery struct {
	scans []scanFn
	sqls  []string
}

func (q *scriptQuery) QueryRow(_ context.Context, sqlText string, _ ...any) pgx.Row {
	q.sqls = append(q.sqls, sqlText)
	if len(q.scans) == 0 {
		return scriptRow{err: errors.New("unexpected query")}
	}
	fn := q.scans[0]
	q.scans = q.scans[1:]
	return scriptRow{scan: fn}
}

type scriptRow struct {
	scan scanFn
	err  error
}

func (r scriptRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return r.scan(dest...)
}

func scanPage(title, status, body string, rev int32) scanFn {
	return func(dest ...any) error {
		if len(dest) != 4 {
			return errors.New("page dest")
		}
		*(dest[0].(*string)) = title
		*(dest[1].(*string)) = status
		*(dest[2].(*string)) = body
		*(dest[3].(*int32)) = rev
		return nil
	}
}

func scanString(v string) scanFn {
	return func(dest ...any) error {
		if len(dest) != 1 {
			return errors.New("string dest")
		}
		*(dest[0].(*string)) = v
		return nil
	}
}

func scanInt(n int) scanFn {
	return func(dest ...any) error {
		if len(dest) != 1 {
			return errors.New("int dest")
		}
		switch p := dest[0].(type) {
		case *int:
			*p = n
		case *int32:
			*p = int32(n)
		default:
			return fmt.Errorf("int dest %T", dest[0])
		}
		return nil
	}
}

func writes(sqls []string) bool {
	for _, sqlText := range sqls {
		low := strings.ToLower(sqlText)
		if strings.Contains(low, "delete") || strings.Contains(low, "drop") || strings.Contains(low, "update wiki_pages") {
			return true
		}
	}
	return false
}
