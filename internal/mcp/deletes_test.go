package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

func TestDeleteToolsGuards(t *testing.T) {
	ctx := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:write"}})
	ids := make([]string, 51)
	for i := range ids {
		ids[i] = "11111111-1111-1111-1111-111111111111"
	}
	if _, _, err := archiveStitchProjectsMCP(nil)(ctx, nil, &archiveProjectsArgs{ProjectIDs: ids, ConfirmToken: "delete"}); err == nil || !strings.Contains(err.Error(), "50") {
		t.Fatal(err)
	}
	if _, _, err := archiveStitchProjectsMCP(nil)(ctx, nil, &archiveProjectsArgs{ProjectIDs: ids[:1], ConfirmToken: "nope"}); err == nil || !strings.Contains(err.Error(), "confirm_token") {
		t.Fatal(err)
	}
	if _, _, err := archiveStitchProjectsMCP(nil)(ctx, nil, &archiveProjectsArgs{ProjectIDs: ids[:1], ConfirmToken: "delete"}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatal(err)
	}
	if _, _, err := wikiDeleteMCP(nil)(context.Background(), nil, &wikiDeleteArgs{Tree: "topic", Slug: "x", DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}
	if _, _, err := wikiDeleteMCP(nil)(ctx, nil, &wikiDeleteArgs{DryRun: true}); err == nil || !strings.Contains(err.Error(), "tree") {
		t.Fatal(err)
	}
	if _, _, err := wikiDeleteMCP(nil)(ctx, nil, &wikiDeleteArgs{Tree: "nope", Slug: "x", ConfirmToken: "delete"}); err == nil || !strings.Contains(err.Error(), "unknown tree") {
		t.Fatal(err)
	}
	if _, _, err := wikiDeleteMCP(nil)(ctx, nil, &wikiDeleteArgs{Tree: "topic", Slug: "x"}); err == nil || !strings.Contains(err.Error(), "confirm_token") {
		t.Fatal(err)
	}
	view := wikiDeleteView(wiki.Page{Tree: "topic", Slug: "x", Title: "X", Status: "stub", Revision: 3}, "dup", true)
	if view["status"] != "would_archive" || view["summary"] != "Deleted: dup" || view["dry_run"] != true {
		t.Fatalf("%v", view)
	}
	if !strings.Contains(view["note"].(string), "stay") {
		t.Fatalf("dry-run note should say the row stays: %v", view)
	}
	gone := wikiDeleteView(wiki.Page{Status: "archived", Revision: 4}, "again", true)
	if gone["status"] != "already_archived" || gone["summary"] != nil || !strings.Contains(gone["note"].(string), "no new revision") {
		t.Fatalf("%v", gone)
	}
	archived, note, keep := wikiArchiveOutcome(false, false)
	if archived != "archived" || !keep || !strings.Contains(note, "kept") {
		t.Fatalf("real archive: %s %q keep=%v", archived, note, keep)
	}
	again, note, keep := wikiArchiveOutcome(true, false)
	if again != "already_archived" || keep || !strings.Contains(note, "no new revision") {
		t.Fatalf("already archive: %s %q keep=%v", again, note, keep)
	}
	if _, _, err := wikiDeleteMCP(nil)(ctx, nil, &wikiDeleteArgs{Tree: "creator", Slug: "show", ConfirmToken: "delete"}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatal(err)
	}
	if _, _, err := deleteStitchRenderJobMCP(nil)(ctx, nil, &deleteJobArgs{JobID: ids[0], ConfirmToken: "delete"}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatal(err)
	}
	if _, _, err := deleteMLJobMCP(nil)(ctx, nil, &deleteJobArgs{JobID: ids[0], DryRun: true}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatal(err)
	}
	deleteMLJobSQL := movedQuery(t, "deleteMLJobSQL")
	if !strings.Contains(deleteMLJobSQL, "ml_jobs") || strings.Contains(deleteMLJobSQL, "videos") {
		t.Fatal(deleteMLJobSQL)
	}
}

func TestDeleteClipsToolSchemaRequiresExplicitIDs(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fixture", Version: "1"}, nil)
	registerDeleteTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "fixture", Version: "1"}, nil)
	cs, err := client.Connect(context.Background(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tool := findTool(t, listed.Tools, "delete_clips")
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err = json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	properties := schema["properties"].(map[string]any)
	if _, ok := properties["ids"]; !ok {
		t.Fatalf("delete_clips ids missing: %#v", schema)
	}
	required := map[string]bool{}
	for _, value := range schema["required"].([]any) {
		required[value.(string)] = true
	}
	if !required["ids"] || required["dry_run"] || required["confirm_token"] {
		t.Fatalf("delete_clips required fields=%v", required)
	}
}

func TestWikiRestoreShape(t *testing.T) {
	ctx := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:write"}})
	if _, _, err := wikiRestoreMCP(nil)(context.Background(), nil, &wikiRestoreArgs{Tree: "topic", Slug: "x", DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}
	if _, _, err := wikiRestoreMCP(nil)(ctx, nil, &wikiRestoreArgs{DryRun: true}); err == nil || !strings.Contains(err.Error(), "tree") {
		t.Fatal(err)
	}
	if _, _, err := wikiRestoreMCP(nil)(ctx, nil, &wikiRestoreArgs{Tree: "nope", Slug: "x", ConfirmToken: "delete"}); err == nil || !strings.Contains(err.Error(), "unknown tree") {
		t.Fatal(err)
	}
	if _, _, err := wikiRestoreMCP(nil)(ctx, nil, &wikiRestoreArgs{Tree: "topic", Slug: "x"}); err == nil || !strings.Contains(err.Error(), "confirm_token") {
		t.Fatal(err)
	}
	if _, _, err := wikiRestoreMCP(nil)(ctx, nil, &wikiRestoreArgs{Tree: "topic", Slug: "x", ConfirmToken: "delete"}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(wikiDeleteToolDescription), "soft-delete") || !strings.Contains(strings.ToLower(wikiDeleteToolDescription), "archive") {
		t.Fatal(wikiDeleteToolDescription)
	}
	view := wikiRestoreView(wiki.RestoreResult{Tree: "topic", Slug: "x", Title: "X", CurrentStatus: "archived", Status: "thin", Revision: 4}, true)
	if view["status"] != "would_restore" || view["current_status"] != "archived" || view["page_status"] != "archived" || view["dry_run"] != true || view["restored_status"] != "thin" {
		t.Fatalf("%v", view)
	}
	if !strings.Contains(view["note"].(string), "stay") {
		t.Fatal(view)
	}
	wrote := wikiRestoreView(wiki.RestoreResult{Tree: "topic", Slug: "x", Title: "X", CurrentStatus: "archived", Status: "real", Revision: 5}, false)
	if wrote["status"] != "restored" || wrote["page_status"] != "real" || wrote["previous_status"] != "archived" || wrote["dry_run"] != false {
		t.Fatalf("%v", wrote)
	}
	if !strings.Contains(wrote["note"].(string), "kept") {
		t.Fatal(wrote)
	}

	srv := newServer(nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var sawDelete, sawRestore bool
	for _, tool := range listed.Tools {
		switch tool.Name {
		case "wiki_delete":
			sawDelete = true
			if tool.Description != wikiDeleteToolDescription || strings.Contains(strings.ToLower(tool.Description), "soft-delete") {
				t.Fatal(tool.Description)
			}
		case "wiki_restore":
			sawRestore = true
			if !strings.Contains(tool.Description, "would_restore") || !strings.Contains(tool.Description, "tombstoned") {
				t.Fatal(tool.Description)
			}
		}
	}
	if !sawDelete || !sawRestore {
		t.Fatalf("delete=%v restore=%v", sawDelete, sawRestore)
	}
}
