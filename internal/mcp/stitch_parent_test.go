package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func shortTestID(last byte) pgtype.UUID {
	var id pgtype.UUID
	id.Bytes[0] = 0x17
	id.Bytes[15] = last
	id.Valid = true
	return id
}

func TestRegisterStitchParentTools(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	RegisterStitchParentTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "fixture", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"set_project_youtube_id":   true,
		"set_project_parent":       true,
		"list_shorts_with_parents": true,
	}
	for _, tool := range listed.Tools {
		delete(want, tool.Name)
	}
	for missing := range want {
		t.Errorf("missing tool %s", missing)
	}
	refused, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{
		Name:      "set_project_parent",
		Arguments: map[string]any{"project_id": "00000000-0000-0000-0000-000000000001", "parent_project_id": nil},
	})
	if err == nil && (refused == nil || !refused.IsError) {
		t.Fatal("set_project_parent without auth was accepted")
	}
	listedShorts, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{
		Name:      "list_shorts_with_parents",
		Arguments: map[string]any{},
	})
	if err == nil && (listedShorts == nil || !listedShorts.IsError) {
		t.Fatal("list_shorts_with_parents without auth was accepted")
	}
}

func TestShortsParentLiveOnlyWhenYouTubeSet(t *testing.T) {
	short := shortTestID(1)
	parent := shortTestID(2)
	title := "L1"
	unset := shortParentRow(shortParentFields{
		ID: short, Title: "S1a", ParentID: parent, ParentTitle: &title,
	})
	if unset["parent_live"] != false {
		t.Fatalf("empty parent youtube was live: %#v", unset)
	}
	if unset["parent_youtube_video_id"] != nil || unset["parent_project_id"] == nil || unset["parent_title"] != "L1" {
		t.Fatalf("unset row: %#v", unset)
	}
	empty := ""
	cleared := shortParentRow(shortParentFields{ID: short, Title: "S1a", ParentYouTubeID: &empty})
	if cleared["parent_live"] != false || cleared["parent_youtube_video_id"] != nil {
		t.Fatalf("empty string was live: %#v", cleared)
	}
	yt := "abcdefghijk"
	set := shortParentRow(shortParentFields{
		ID: short, Title: "S1a", ParentID: parent, ParentTitle: &title, ParentYouTubeID: &yt,
	})
	if set["parent_live"] != true || set["parent_youtube_video_id"] != yt {
		t.Fatalf("set parent youtube was not live: %#v", set)
	}
	raw, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"parent_live":true`) {
		t.Fatalf("json: %s", raw)
	}
}

func TestShortsParentPageCursor(t *testing.T) {
	if got := normalizeShortParentLimit(0); got != shortParentDefaultLimit {
		t.Fatalf("default limit %d", got)
	}
	if got := normalizeShortParentLimit(shortParentMaxLimit + 9); got != shortParentMaxLimit {
		t.Fatalf("max limit %d", got)
	}
	when := time.Date(2026, 10, 17, 1, 2, 3, 4, time.UTC)
	rows := []shortParentFields{
		{ID: shortTestID(1), Title: "newer", UpdatedAt: when.Add(time.Second)},
		{ID: shortTestID(2), Title: "older", UpdatedAt: when, ParentYouTubeID: youtubePtr("dQw4w9WgXcQ")},
		{ID: shortTestID(3), Title: "held"},
	}
	page, next, more := pageShortParents(rows, 2)
	if !more || len(page) != 2 || next == nil {
		t.Fatalf("page=%d more=%v next=%v", len(page), more, next)
	}
	if page[0]["parent_live"] != false || page[1]["parent_live"] != true {
		t.Fatalf("page live flags: %#v", page)
	}
	at, id, err := decodeShortParentCursor(next.(string))
	if err != nil || !at.Equal(when) || id != shortTestID(2) {
		t.Fatalf("cursor at=%s id=%v err=%v", at, id, err)
	}
	if _, _, err := decodeShortParentCursor("@@@"); err == nil || !strings.Contains(err.Error(), "invalid cursor") {
		t.Fatalf("bad cursor: %v", err)
	}
	done, next, more := pageShortParents(rows[:1], 2)
	if more || next != nil || len(done) != 1 {
		t.Fatalf("finished page more=%v next=%v len=%d", more, next, len(done))
	}
}

func TestListShortsWithParentsSQL(t *testing.T) {
	for _, want := range []string{
		"s.parent_project_id",
		"s.youtube_video_id",
		"p.youtube_video_id",
		"p.title",
		"s.created_by = $1",
		"parent_project_id IS NULL",
		"(s.updated_at, s.id) <",
		"ORDER BY s.updated_at DESC, s.id DESC",
		"LIMIT $5",
		"height",
		"width",
	} {
		if !strings.Contains(listShortsWithParentsSQL, want) {
			t.Fatalf("list sql missing %s", want)
		}
	}
	attachProjectParentSQL := movedQuery(t, "attachProjectParentSQL")
	for _, want := range []string{"parent_project_id", "youtube_video_id", "p.title"} {
		if !strings.Contains(attachProjectParentSQL, want) {
			t.Fatalf("attach sql missing %s", want)
		}
	}
}

func TestAttachProjectParentOmitsWhenUnknown(t *testing.T) {
	payload := map[string]any{"title": "S1a"}
	AttachProjectParent(context.Background(), nil, shortTestID(1), payload)
	AttachProjectParent(context.Background(), &db.DatabaseConnection{}, pgtype.UUID{}, payload)
	AttachProjectParent(nil, nil, pgtype.UUID{}, nil)
	if _, ok := payload["parent_project_id"]; ok || payload["title"] != "S1a" {
		t.Fatalf("payload changed: %#v", payload)
	}
}

func youtubePtr(v string) *string { return &v }
