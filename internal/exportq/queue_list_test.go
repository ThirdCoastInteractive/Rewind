package exportq

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestQueueUsesListingQueryNotSnapshot(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	src, err := os.ReadFile(filepath.Join(filepath.Dir(file), "service.go"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	start := strings.Index(text, "func (s *Service) Queue(")
	end := strings.Index(text, "func (s *Service) Detail(")
	if start < 0 || end < start {
		t.Fatal("queue function missing")
	}
	body := text[start:end]
	if !strings.Contains(body, "s.listingQuery(") {
		t.Fatal("queue does not use the listing query")
	}
	for _, banned := range []string{"Snapshot(", "snapshotSQL", "document_snapshot", ".authorize", "stitch_export_is_short", "jsonb_array_elements"} {
		if strings.Contains(body, banned) {
			t.Fatalf("queue scans the snapshot builder via %s", banned)
		}
	}
	if !strings.Contains(queueFromListingSQL, "count(*) FILTER") {
		t.Fatal("queue counts are not in SQL")
	}
	for _, banned := range []string{"document_snapshot", "stitch_export_is_short", "jsonb_array_elements", "Snapshot("} {
		if strings.Contains(queueFromListingSQL, banned) {
			t.Fatalf("queue SQL scans the snapshot builder via %s", banned)
		}
	}

	user := "11111111-1111-1111-1111-111111111111"
	called := false
	svc := New(nil, func(context.Context, Actor, string) (bool, error) {
		called = true
		return false, nil
	})
	sqlText, args, err := svc.listingQuery(Actor{Admin: true, UserID: user}, ListOptions{Lane: "all", Status: []string{"queued", "processing"}, AllUsers: true})
	if err != nil || called {
		t.Fatalf("admin listing query err=%v authorize called=%v", err, called)
	}
	for _, want := range []string{"ANY($2::text[])", "j.queue_orientation", "j.id=$9::uuid", "count(*) FILTER"} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("listing query missing %s", want)
		}
	}
	if strings.Contains(sqlText, "created_by") || strings.Contains(sqlText, "document_snapshot") {
		t.Fatalf("admin queue SQL should not scope or read snapshots: %s", sqlText)
	}
	if len(args) != 10 {
		t.Fatalf("admin args=%d", len(args))
	}

	sqlText, args, err = svc.listingQuery(Actor{UserID: user}, ListOptions{Lane: "all", Status: []string{"queued", "processing"}})
	if err != nil || called {
		t.Fatalf("owner listing query err=%v authorize called=%v", err, called)
	}
	if !strings.Contains(sqlText, "j.created_by=$11::uuid") || len(args) != 11 || args[10] != user {
		t.Fatalf("owner sql missing created_by or args=%v", args)
	}

	sqlText, args, err = svc.listingQuery(Actor{UserID: "not-a-user"}, ListOptions{})
	if err != nil || called || len(args) != 0 || !strings.Contains(sqlText, "WHERE false") {
		t.Fatalf("bad owner sql=%s args=%v err=%v called=%v", sqlText, args, err, called)
	}

	where, _, err := svc.listingWhere(Actor{UserID: user}, ListOptions{Lane: "all"})
	if err != nil || strings.Contains(where, "created_by") {
		t.Fatalf("list filter must keep per-row auth unless listingScope: %s %v", where, err)
	}
	plain := New(nil, nil)
	where, args, err = plain.listingWhere(Actor{UserID: user}, ListOptions{Lane: "all"})
	if err != nil || !strings.Contains(where, "j.created_by=$11::uuid") || len(args) != 11 {
		t.Fatalf("nil authorize where=%s args=%d err=%v", where, len(args), err)
	}
	where, args, err = plain.listingWhere(Actor{Admin: true}, ListOptions{ID: user})
	if err != nil || where != "j.id=$1::uuid" || len(args) != 1 {
		t.Fatalf("single id where=%s args=%d err=%v", where, len(args), err)
	}
	where, args, err = plain.listingWhere(Actor{UserID: user}, ListOptions{ID: user})
	if err != nil || where != "j.id=$1::uuid AND j.created_by=$2::uuid" || len(args) != 2 {
		t.Fatalf("owned id where=%s args=%d err=%v", where, len(args), err)
	}
	if _, _, err = plain.listingWhere(Actor{Admin: true}, ListOptions{ID: "936f47e2-0000"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("truncated id err=%v", err)
	}
}
