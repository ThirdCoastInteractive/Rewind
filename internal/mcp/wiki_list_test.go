package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

func TestWikiBulkAndMoveRequireWrite(t *testing.T) {
	bulk := wikiBulkStatusMCP(nil)
	if _, _, err := bulk(context.Background(), nil, &wikiBulkArgs{Action: "archive", Tree: "topic", Slugs: []string{"x"}}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatalf("dry run without a database should fail closed, got %v", err)
	}
	ctx := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:write"}})
	if _, _, err := bulk(ctx, nil, &wikiBulkArgs{Action: "archive", Tree: "topic", Slugs: []string{"x"}, ConfirmToken: deleteConfirmToken}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatalf("confirmed run without a database should fail closed, got %v", err)
	}
	move := wikiMomentMoveMCP(nil)
	if _, _, err := move(context.Background(), nil, &wikiMomentArgs{Slug: "a", ToSlug: "b", WindowIDs: []string{"00000000-0000-0000-0000-000000000001"}}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("move without write: %v", err)
	}
	keep := wikiMomentKeepMCP(nil)
	if _, _, err := keep(ctx, nil, &wikiMomentArgs{Slug: "a", WindowIDs: []string{"00000000-0000-0000-0000-000000000001"}}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatalf("keep with write and no database: %v", err)
	}
}

func TestWikiMomentDryRunDoesNotWrite(t *testing.T) {
	ctx := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:write"}})
	id := "00000000-0000-0000-0000-000000000001"
	moveArgs := &wikiMomentArgs{Slug: "Ella Langley", ToSlug: "Casey Musgraves", WindowIDs: []string{id}, DryRun: true}
	if _, _, err := wikiMomentMoveMCP(nil)(ctx, nil, moveArgs); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatalf("dry run without a database: %v", err)
	}

	prevMove, prevKeep, prevCount := moveWikiMoments, keepWikiMoments, countWikiMoments
	t.Cleanup(func() {
		moveWikiMoments, keepWikiMoments, countWikiMoments = prevMove, prevKeep, prevCount
	})
	var moves, keeps int
	var counted string
	matched := 2
	moveWikiMoments = func(context.Context, *db.DatabaseConnection, string, []pgtype.UUID, string, string, wiki.Actor) (int, error) {
		moves++
		return 3, nil
	}
	keepWikiMoments = func(context.Context, *db.DatabaseConnection, string, []pgtype.UUID, wiki.Actor) (int, error) {
		keeps++
		return 4, nil
	}
	countWikiMoments = func(_ context.Context, _ *db.DatabaseConnection, slug string, ids []pgtype.UUID) (int, error) {
		counted = slug
		if len(ids) != 1 {
			t.Fatalf("ids=%d", len(ids))
		}
		return matched, nil
	}
	dbc := &db.DatabaseConnection{}

	res, _, err := wikiMomentMoveMCP(dbc)(ctx, nil, moveArgs)
	if err != nil {
		t.Fatal(err)
	}
	body := wikiToolJSON(t, res)
	if body["dry_run"] != true || body["status"] != "would_move" || body["to_slug"] != "casey-musgraves" || body["moved"] != 2.0 {
		t.Fatalf("%v", body)
	}
	if counted != "ella-langley" || moves != 0 || keeps != 0 {
		t.Fatalf("counted=%s moves=%d keeps=%d", counted, moves, keeps)
	}

	matched = 0
	if _, _, err = wikiMomentMoveMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: "ella-langley", ToSlug: "other", WindowIDs: []string{id}, DryRun: true}); err == nil || err.Error() != "no moments matched" {
		t.Fatalf("bogus window: %v", err)
	}
	if moves != 0 || keeps != 0 {
		t.Fatal("bogus window wrote")
	}
	matched = 2

	if _, _, err = wikiMomentMoveMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: "Ella Langley", ToSlug: "ella-langley", WindowIDs: []string{id}, DryRun: true}); err == nil || err.Error() != "from and to topics are required" {
		t.Fatalf("from==to: %v", err)
	}
	if _, _, err = wikiMomentMoveMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: " ", ToSlug: "other", WindowIDs: []string{id}, DryRun: true}); err == nil || err.Error() != "from and to topics are required" {
		t.Fatalf("empty slug: %v", err)
	}
	if _, _, err = wikiMomentMoveMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: "a", ToSlug: "b", DryRun: true}); err == nil || !strings.Contains(err.Error(), "window_ids") {
		t.Fatalf("empty windows: %v", err)
	}
	if _, _, err = wikiMomentMoveMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: "a", ToSlug: "b", WindowIDs: []string{"nope"}, DryRun: true}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatalf("malformed window: %v", err)
	}
	if moves != 0 || keeps != 0 {
		t.Fatal("rejected dry run wrote")
	}

	res, _, err = wikiMomentKeepMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: "Ella Langley", WindowIDs: []string{id}, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	body = wikiToolJSON(t, res)
	if body["dry_run"] != true || body["status"] != "would_keep" || body["kept"] != 2.0 || body["slug"] != "ella-langley" {
		t.Fatalf("%v", body)
	}
	if keeps != 0 || moves != 0 {
		t.Fatal("keep dry run wrote")
	}
	matched = 0
	if _, _, err = wikiMomentKeepMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: "ella-langley", WindowIDs: []string{id}, DryRun: true}); err == nil || err.Error() != "no moments matched" {
		t.Fatalf("keep bogus: %v", err)
	}
	if _, _, err = wikiMomentKeepMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: " ", WindowIDs: []string{id}, DryRun: true}); err == nil || err.Error() != "topic and window_ids are required" {
		t.Fatalf("keep empty slug: %v", err)
	}
	if keeps != 0 {
		t.Fatal("keep dry run wrote")
	}

	if _, _, err = wikiMomentMoveMCP(nil)(context.Background(), nil, moveArgs); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("dry run without write: %v", err)
	}

	matched = 2
	res, _, err = wikiMomentMoveMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: "ella-langley", ToSlug: "casey-musgraves", WindowIDs: []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	body = wikiToolJSON(t, res)
	if _, ok := body["dry_run"]; ok || body["moved"] != 3.0 || moves != 1 {
		t.Fatalf("write path body=%v moves=%d", body, moves)
	}
	res, _, err = wikiMomentKeepMCP(dbc)(ctx, nil, &wikiMomentArgs{Slug: "ella-langley", WindowIDs: []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	body = wikiToolJSON(t, res)
	if _, ok := body["dry_run"]; ok || body["kept"] != 4.0 || keeps != 1 {
		t.Fatalf("keep write path body=%v keeps=%d", body, keeps)
	}
}

func TestWikiListOmitsArchived(t *testing.T) {
	prev := listWikiPages
	t.Cleanup(func() { listWikiPages = prev })
	var got wiki.ListFilter
	var calls int
	listWikiPages = func(_ context.Context, _ *db.DatabaseConnection, f wiki.ListFilter) (wiki.ListResult, error) {
		calls++
		got = f
		return wiki.ListResult{
			Pages:          []wiki.Page{{Slug: "keep", Title: "Keep", Status: "real"}, {Slug: "gone", Title: "Gone", Status: "archived", Body: "SECRET-BODY"}},
			Total:          2,
			CountsByStatus: map[string]int{"real": 1, "archived": 4},
		}, nil
	}
	res, _, err := wikiListMCP(nil)(context.Background(), nil, &wikiListArgs{Status: []string{"real", "Archived"}})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(got.Status) != 1 || got.Status[0] != "real" {
		t.Fatalf("filter=%v calls=%d", got.Status, calls)
	}
	body := wikiToolJSON(t, res)
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "SECRET-BODY") || strings.Contains(string(raw), "gone") || strings.Contains(string(raw), `"archived"`) {
		t.Fatalf("list exposed an archived page: %s", raw)
	}
	if !strings.Contains(string(raw), "keep") {
		t.Fatalf("list dropped the live page: %s", raw)
	}

	calls = 0
	res, _, err = wikiListMCP(nil)(context.Background(), nil, &wikiListArgs{Status: []string{"archived"}})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("archived-only list queried the store")
	}
	body = wikiToolJSON(t, res)
	pages, _ := body["pages"].([]any)
	if len(pages) != 0 || body["total"] != 0.0 {
		t.Fatalf("%v", body)
	}

	res, _, err = wikiBulkStatusMCP(&db.DatabaseConnection{})(context.Background(), nil, &wikiBulkArgs{
		Action: "restore", Tree: "topic", Status: []string{"archived"}, DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	body = wikiToolJSON(t, res)
	if body["count"] != 0.0 || body["dry_run"] != true {
		t.Fatalf("%v", body)
	}
	slugs, _ := body["slugs"].([]any)
	if len(slugs) != 0 {
		t.Fatalf("bulk listed archived slugs: %v", body)
	}
}

func TestWikiListCursorNullWhenFinished(t *testing.T) {
	finished, err := json.MarshalIndent(wikiListPayload(wiki.ListResult{
		Total: 10, CountsByStatus: map[string]int{"stub": 10}, HasMore: false, NextCursor: 0,
	}), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	text := string(finished)
	if !strings.Contains(text, `"has_more": false`) || !strings.Contains(text, `"next_cursor": null`) {
		t.Fatal(text)
	}
	if strings.Contains(text, `"next_cursor": 0`) {
		t.Fatal(text)
	}
	var decoded map[string]any
	if err := json.Unmarshal(finished, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["has_more"]; !ok || decoded["has_more"] != false || decoded["next_cursor"] != nil {
		t.Fatalf("%#v", decoded)
	}

	more, err := json.MarshalIndent(wikiListPayload(wiki.ListResult{HasMore: true, NextCursor: 200, Total: 400}), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(more), `"has_more": true`) || !strings.Contains(string(more), `"next_cursor": 200`) {
		t.Fatal(string(more))
	}

	zero, err := json.MarshalIndent(wikiListPayload(wiki.ListResult{HasMore: true, NextCursor: 0, Total: 3}), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(zero), `"has_more": true`) || !strings.Contains(string(zero), `"next_cursor": 0`) || strings.Contains(string(zero), `"next_cursor": null`) {
		t.Fatal(string(zero))
	}
}

func wikiToolJSON(t *testing.T, res *mcpsdk.CallToolResult) map[string]any {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty result")
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("%T", res.Content[0])
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text.Text), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
