package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestStitchLibraryToolsRegistered(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerStitchLibraryTools(srv, nil)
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
		"list_stitch_folders":      true,
		"list_stitch_projects":     true,
		"create_stitch_folder":     true,
		"rename_stitch_folder":     true,
		"delete_stitch_folder":     true,
		"move_stitch_project":      true,
		"archive_stitch_project":   true,
		"unarchive_stitch_project": true,
		"delete_stitch_project":    true,
	}
	for _, tool := range listed.Tools {
		delete(want, tool.Name)
	}
	for missing := range want {
		t.Errorf("missing stitch library tool %s", missing)
	}
	listProjects := findTool(t, listed.Tools, "list_stitch_projects")
	if !strings.Contains(listProjects.Description, "1..500") || !strings.Contains(listProjects.Description, "next_cursor") || !strings.Contains(listProjects.Description, "source_video_ids") || !strings.Contains(listProjects.Description, "video_id") || !strings.Contains(listProjects.Description, "RFC3339Nano") {
		t.Fatalf("list_stitch_projects description missing keyset paging: %s", listProjects.Description)
	}
	deleteProject := findTool(t, listed.Tools, "delete_stitch_project")
	var deleteProjectSchema map[string]any
	if raw, err := json.Marshal(deleteProject.InputSchema); err != nil || json.Unmarshal(raw, &deleteProjectSchema) != nil {
		t.Fatalf("decode delete_stitch_project schema: err=%v", err)
	}
	if _, ok := deleteProjectSchema["properties"].(map[string]any)["delete_orphan_clips"]; !ok || !strings.Contains(deleteProject.Description, "default") {
		t.Fatalf("delete_stitch_project does not document optional orphan cleanup: schema=%#v description=%q", deleteProjectSchema, deleteProject.Description)
	}
	refused, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: "delete_stitch_project", Arguments: map[string]any{"project_id": "00000000-0000-0000-0000-000000000001", "confirm": false}})
	if err == nil && (refused == nil || !refused.IsError) {
		t.Fatal("delete without confirm was accepted")
	}
}

func TestFolderPath(t *testing.T) {
	if got := FolderPath([]string{"Shows", "PPP", "Tuesday"}); got != "Shows / PPP / Tuesday" {
		t.Fatalf("got %q", got)
	}
	if got := FolderPath(nil); got != "" {
		t.Fatalf("nil got %q", got)
	}
	if got := FolderPath([]string{}); got != "" {
		t.Fatalf("empty got %q", got)
	}
}

func TestMoveStitchProjectResult(t *testing.T) {
	projectID := "11111111-1111-1111-1111-111111111111"
	folderID := "22222222-2222-2222-2222-222222222222"
	filed := moveStitchProjectResult(projectID, folderID, "Tuesday", FolderPath([]string{"Shows", "PPP", "Tuesday"}))
	assertMoveStitchResult(t, filed, map[string]any{
		"project_id":  projectID,
		"folder_id":   folderID,
		"folder_name": "Tuesday",
		"folder_path": "Shows / PPP / Tuesday",
	})

	unfiled := moveStitchProjectResult(projectID, nil, "", "")
	raw, err := json.Marshal(unfiled)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) || !strings.Contains(string(raw), `"folder_id":null`) {
		t.Fatalf("unfiled folder_id was not null: %s", raw)
	}
	assertMoveStitchResult(t, unfiled, map[string]any{
		"project_id":  projectID,
		"folder_id":   nil,
		"folder_name": "",
		"folder_path": "",
	})
}

func TestMoveStitchFolderLocation(t *testing.T) {
	shows := testStitchFolder("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "Shows", pgtype.UUID{})
	ppp := testStitchFolder("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "PPP", shows.ID)
	tuesday := testStitchFolder("cccccccc-cccc-cccc-cccc-cccccccccccc", "Tuesday", ppp.ID)
	lookup := stitchFolderMap{shows.ID.Bytes: shows, ppp.ID.Bytes: ppp, tuesday.ID.Bytes: tuesday}

	name, path := stitchFolderLocation(context.Background(), lookup, tuesday)
	if name != "Tuesday" || path != "Shows / PPP / Tuesday" {
		t.Fatalf("path got %q %q", name, path)
	}

	missingParent := testStitchFolder("cccccccc-cccc-cccc-cccc-cccccccccccc", "Tuesday", testUUID("dddddddd-dddd-dddd-dddd-dddddddddddd"))
	name, path = stitchFolderLocation(context.Background(), lookup, missingParent)
	if name != "Tuesday" || path != "Tuesday" {
		t.Fatalf("missing parent got %q %q", name, path)
	}

	partialParent := testStitchFolder("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "PPP", testUUID("dddddddd-dddd-dddd-dddd-dddddddddddd"))
	partialDest := testStitchFolder("cccccccc-cccc-cccc-cccc-cccccccccccc", "Tuesday", partialParent.ID)
	name, path = stitchFolderLocation(context.Background(), stitchFolderMap{partialParent.ID.Bytes: partialParent}, partialDest)
	if name != "Tuesday" || path != "PPP / Tuesday" {
		t.Fatalf("partial path got %q %q", name, path)
	}

	if name, path = stitchFolderLocation(context.Background(), lookup, nil); name != "" || path != "" {
		t.Fatalf("nil dest got %q %q", name, path)
	}
}

type stitchFolderMap map[[16]byte]*db.StitchFolder

func (m stitchFolderMap) GetStitchFolder(_ context.Context, id pgtype.UUID) (*db.StitchFolder, error) {
	folder, ok := m[id.Bytes]
	if !ok || folder == nil {
		return nil, errors.New("missing folder")
	}
	return folder, nil
}

func testUUID(id string) pgtype.UUID {
	return pgtype.UUID{Bytes: uuid.MustParse(id), Valid: true}
}

func testStitchFolder(id, name string, parent pgtype.UUID) *db.StitchFolder {
	return &db.StitchFolder{ID: testUUID(id), Name: name, ParentID: parent}
}

func TestFolderPathMissingParent(t *testing.T) {
	shows := testStitchFolder("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "Kino Casino", pgtype.UUID{})
	day := testStitchFolder("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "2026-10-08", shows.ID)
	shorts := testStitchFolder("cccccccc-cccc-cccc-cccc-cccccccccccc", "Shorts", day.ID)
	orphan := testStitchFolder("dddddddd-dddd-dddd-dddd-dddddddddddd", "Shorts", testUUID("eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"))
	refs := []stitchFolderRef{
		{ID: shorts.ID, ParentID: shorts.ParentID, Name: shorts.Name},
		{ID: shows.ID, ParentID: shows.ParentID, Name: shows.Name},
		{ID: day.ID, ParentID: day.ParentID, Name: day.Name},
		{ID: orphan.ID, ParentID: orphan.ParentID, Name: orphan.Name},
	}
	paths := stitchFolderPathIndex(refs)
	if paths[shorts.ID.Bytes] != "Kino Casino / 2026-10-08 / Shorts" {
		t.Fatalf("path %q", paths[shorts.ID.Bytes])
	}
	if paths[orphan.ID.Bytes] != "Shorts" {
		t.Fatalf("missing parent path %q", paths[orphan.ID.Bytes])
	}
	listed := stitchFolderList([]*db.ListStitchFoldersForUserRow{
		{ID: shows.ID, Name: shows.Name, ProjectCount: 0},
		{ID: day.ID, ParentID: day.ParentID, Name: day.Name, ProjectCount: 0},
		{ID: shorts.ID, ParentID: shorts.ParentID, Name: shorts.Name, ProjectCount: 2},
		{ID: orphan.ID, ParentID: orphan.ParentID, Name: orphan.Name, ProjectCount: 1},
		nil,
	})
	if len(listed) != 4 || listed[2]["folder_path"] != "Kino Casino / 2026-10-08 / Shorts" || listed[3]["folder_path"] != "Shorts" || listed[2]["project_count"] != int64(2) {
		t.Fatalf("list %#v", listed)
	}
	if listed[2]["parent_id"] != uuidString(day.ID) || listed[3]["parent_id"] != uuidString(orphan.ParentID) {
		t.Fatalf("parents %#v", listed)
	}

	a := stitchFolderRef{ID: testUUID("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaab"), ParentID: testUUID("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbc"), Name: "A"}
	b := stitchFolderRef{ID: a.ParentID, ParentID: a.ID, Name: "B"}
	cycled := stitchFolderPathIndex([]stitchFolderRef{a, b})
	if !strings.Contains(cycled[a.ID.Bytes], "A") || !strings.Contains(cycled[b.ID.Bytes], "B") {
		t.Fatalf("cycle paths %#v", cycled)
	}
}

func TestListStitchProjectsFilters(t *testing.T) {
	if stitchProjectListDefault != 50 || stitchProjectListMax != 500 {
		t.Fatalf("limits default %d max %d", stitchProjectListDefault, stitchProjectListMax)
	}
	all, err := parseListStitchProjectsArgs(nil)
	if err != nil || all.FolderMode != "all" || all.ArchivedMode != "active" || all.TitleLike != "" {
		t.Fatalf("default %#v %v", all, err)
	}
	blank, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{FolderID: "  "})
	if err != nil || blank.FolderMode != "all" {
		t.Fatalf("empty folder %#v %v", blank, err)
	}
	unfiled, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{FolderID: "unfiled"})
	if err != nil || unfiled.FolderMode != "unfiled" {
		t.Fatalf("unfiled %#v %v", unfiled, err)
	}
	folderID := "22222222-2222-2222-2222-222222222222"
	videoID := "33333333-3333-3333-3333-333333333333"
	minDur, maxDur := 1.0, 8.0
	filed, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{
		FolderID: folderID, Q: " cut ", VideoID: videoID, Orientation: "Portrait",
		Archived: "all", MinDurationSeconds: &minDur, MaxDurationSeconds: &maxDur,
	})
	if err != nil || filed.FolderMode != "folder" || uuidString(filed.FolderID) != folderID || filed.Title != "cut" || filed.TitleLike != `%cut%` || filed.VideoID != videoID || filed.Orientation != "portrait" || filed.ArchivedMode != "all" {
		t.Fatalf("filed %#v %v", filed, err)
	}
	archivedOnly, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{Archived: true})
	if err != nil || archivedOnly.ArchivedMode != "archived" {
		t.Fatalf("archived true %#v %v", archivedOnly, err)
	}
	active, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{Archived: false})
	if err != nil || active.ArchivedMode != "active" {
		t.Fatalf("archived false %#v %v", active, err)
	}
	for _, bad := range []*listStitchProjectsArgs{
		{FolderID: "nope"},
		{VideoID: "nope"},
		{Orientation: "square"},
		{Archived: "maybe"},
		{MinDurationSeconds: floatPtr(-1)},
		{MinDurationSeconds: floatPtr(5), MaxDurationSeconds: floatPtr(1)},
		{Cursor: "@@@"},
	} {
		if _, err := parseListStitchProjectsArgs(bad); err == nil {
			t.Fatalf("accepted %#v", bad)
		}
	}
	escaped := stitchTitleLike(`100%_cut\`)
	if escaped != `%100\%\_cut\\%` {
		t.Fatalf("like %q", escaped)
	}

	doc := []byte(`[{"video_id":"33333333-3333-3333-3333-333333333333","start_us":0,"duration_us":5000000},{"video_id":"33333333-3333-3333-3333-333333333333","start_us":4000000,"duration_us":3000000},{"type":"title","start_us":7000000,"duration_us":1000000}]`)
	seconds, videos := stitchSegmentMetrics(doc)
	if seconds != 8 || len(videos) != 1 || videos[0] != videoID {
		t.Fatalf("document metrics %v %v", seconds, videos)
	}
	legacy := []byte(`[{"video_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","duration":10},{"video_id":"bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb","start_ts":1,"end_ts":5,"transition":{"type":"fade","duration":1}}]`)
	seconds, videos = stitchSegmentMetrics(legacy)
	if seconds != 13 || len(videos) != 2 {
		t.Fatalf("legacy metrics %v %v", seconds, videos)
	}
	width, height := "1080", "1920"
	if stitchOrientation(&width, &height) != "portrait" {
		t.Fatal("portrait")
	}
	width, height = "1920", "1080"
	if stitchOrientation(&width, &height) != "landscape" {
		t.Fatal("landscape")
	}
	width, height = "1080", "1080"
	if stitchOrientation(&width, &height) != "landscape" {
		t.Fatal("square")
	}
	if stitchOrientation(nil, nil) != "" || stitchOrientation(&width, nil) != "" {
		t.Fatal("missing canvas")
	}

	folder := testUUID(folderID)
	path := "Kino Casino / 2026-10-08 / Shorts"
	rows := []stitchProjectCandidate{
		{ID: testUUID("11111111-1111-1111-1111-111111111111"), Title: "Kept", FolderID: folder, Revision: 4, Width: strPtr("1080"), Height: strPtr("1920"), Segments: doc, Archived: true},
		{ID: testUUID("44444444-4444-4444-4444-444444444444"), Title: "Wide", FolderID: folder, Revision: 1, Width: strPtr("1920"), Height: strPtr("1080"), Segments: doc},
		{ID: pgtype.UUID{}, Title: "skip"},
		{ID: testUUID("55555555-5555-5555-5555-555555555555"), Title: "Unfiled", Revision: 2, Width: strPtr("1080"), Height: strPtr("1920"), Segments: doc},
	}
	filter := stitchProjectFilter{VideoID: videoID, Orientation: "portrait", MinDuration: floatPtr(8), MaxDuration: floatPtr(8)}
	got := stitchProjectResults(rows, map[[16]byte]string{folder.Bytes: path}, filter)
	if len(got) != 2 {
		t.Fatalf("results %#v", got)
	}
	if got[0]["title"] != "Kept" || got[0]["folder_id"] != folderID || got[0]["folder_path"] != path || got[0]["duration_seconds"] != float64(8) || got[0]["revision"] != int64(4) || got[0]["archived"] != true {
		t.Fatalf("kept %#v", got[0])
	}
	keptJSON, err := json.Marshal(got[0])
	if err != nil || !strings.Contains(string(keptJSON), `"archived":true`) {
		t.Fatalf("archived json %s %v", keptJSON, err)
	}
	raw, err := json.Marshal(got[0]["source_video_ids"])
	if err != nil || string(raw) != `["`+videoID+`"]` {
		t.Fatalf("videos %s", raw)
	}
	if got[1]["folder_id"] != nil || got[1]["folder_path"] != "" || got[1]["title"] != "Unfiled" || got[1]["archived"] != false {
		t.Fatalf("unfiled %#v", got[1])
	}
	unfiledJSON, err := json.Marshal(got[1])
	if err != nil || !strings.Contains(string(unfiledJSON), `"archived":false`) {
		t.Fatalf("active archived json %s %v", unfiledJSON, err)
	}

	many := make([]stitchProjectCandidate, 0, 51)
	for i := 0; i < 51; i++ {
		many = append(many, stitchProjectCandidate{ID: testUUID(fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)), Title: fmt.Sprintf("p%02d", i), Revision: int64(i)})
	}
	capped := stitchProjectResults(many, nil, stitchProjectFilter{})
	if len(capped) != 50 || capped[0]["title"] != "p00" || capped[49]["title"] != "p49" {
		t.Fatalf("cap %d %v", len(capped), capped)
	}
	page, next, total, err := stitchProjectPage(many, nil, stitchProjectFilter{})
	if err != nil || len(page) != 50 || total != 51 || next == "" {
		t.Fatalf("first page %d total %d next %q err %v", len(page), total, next, err)
	}
	page, next, total, err = stitchProjectPage(many, nil, stitchProjectFilter{Cursor: next})
	if err != nil || len(page) != 1 || page[0]["title"] != "p50" || next != "" || total != 51 {
		t.Fatalf("second page %#v next %q total %d err %v", page, next, total, err)
	}
	page, next, total, err = stitchProjectPage(many, nil, stitchProjectFilter{Cursor: encodeStitchProjectCursor(time.Time{}, many[len(many)-1].ID)})
	if err != nil || len(page) != 0 || next != "" || total != 51 {
		t.Fatalf("past end %#v next %q total %d err %v", page, next, total, err)
	}
}

func TestListStitchProjectsLimitAndCursor(t *testing.T) {
	five, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{Limit: 5})
	if err != nil || five.Limit != 5 || five.Cursor != "" {
		t.Fatalf("limit 5 %#v %v", five, err)
	}
	zero, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{})
	if err != nil || zero.Limit != 50 || zero.Cursor != "" {
		t.Fatalf("limit 0 %#v %v", zero, err)
	}
	omitted, err := parseListStitchProjectsArgs(nil)
	if err != nil || omitted.Limit != 50 {
		t.Fatalf("nil %#v %v", omitted, err)
	}
	kept, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{Limit: 100})
	if err != nil || kept.Limit != 100 {
		t.Fatalf("limit 100 %#v %v", kept, err)
	}
	clamped, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{Limit: 900})
	if err != nil || clamped.Limit != 500 {
		t.Fatalf("limit 900 %#v %v", clamped, err)
	}
	low, err := parseListStitchProjectsArgs(&listStitchProjectsArgs{Limit: -3})
	if err != nil || low.Limit != 1 {
		t.Fatalf("limit -3 %#v %v", low, err)
	}
	if _, err = parseListStitchProjectsArgs(&listStitchProjectsArgs{Cursor: "@@@"}); err == nil {
		t.Fatal("invalid cursor was accepted")
	}
	if _, err = parseListStitchProjectsArgs(&listStitchProjectsArgs{Cursor: base64.StdEncoding.EncodeToString([]byte("not-a-cursor"))}); err == nil {
		t.Fatal("undecodable cursor was accepted")
	}

	at := time.Date(2026, 10, 17, 15, 4, 5, 123456789, time.UTC)
	id := testUUID("00000000-0000-0000-0000-000000000006")
	encoded := encodeStitchProjectCursor(at, id)
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || string(payload) != at.Format(time.RFC3339Nano)+"|"+uuidString(id) {
		t.Fatalf("cursor encoding %q %v", payload, err)
	}
	gotAt, gotID, ok, err := decodeStitchProjectCursor(encoded)
	if err != nil || !ok || !gotAt.Equal(at) || uuidString(gotID) != uuidString(id) {
		t.Fatalf("round trip %v %s %v %v", gotAt, uuidString(gotID), ok, err)
	}

	many := make([]stitchProjectCandidate, 0, 6)
	for i := 0; i < 6; i++ {
		many = append(many, stitchProjectCandidate{
			ID:        testUUID(fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)),
			Title:     fmt.Sprintf("p%02d", i),
			UpdatedAt: at.Add(-time.Duration(i) * time.Second),
		})
	}
	page, next, total, err := stitchProjectPage(many, nil, five)
	if err != nil || len(page) != 5 || total != 6 || next == "" || page[0]["archived"] != false || page[4]["title"] != "p04" {
		t.Fatalf("page %d next %q total %d err %v row %#v", len(page), next, total, err, page[0])
	}
	body := stitchProjectListResult(page, next, total)
	if body["next_cursor"] != next || body["total"] != 6 {
		t.Fatalf("more %#v", body)
	}
	raw, err := json.Marshal(body)
	if err != nil || !strings.Contains(string(raw), `"next_cursor":"`) || !strings.Contains(string(raw), `"archived":false`) || strings.Contains(string(raw), "next_offset") || strings.Contains(string(raw), "has_more") {
		t.Fatalf("more json %s %v", raw, err)
	}
	endPage, endNext, endTotal, err := stitchProjectPage(many[:5], nil, five)
	if err != nil {
		t.Fatal(err)
	}
	end := stitchProjectListResult(endPage, endNext, endTotal)
	raw, err = json.Marshal(end)
	if err != nil || !strings.Contains(string(raw), `"next_cursor":""`) || strings.Contains(string(raw), `"next_cursor":null`) {
		t.Fatalf("end cursor %s %v", raw, err)
	}
	if end["next_cursor"] != "" || end["total"] != 5 || len(endPage) != 5 {
		t.Fatalf("end %#v page %d", end, len(endPage))
	}
}

func TestListStitchProjectsKeysetPage(t *testing.T) {
	const n = 120
	base := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	target := "33333333-3333-3333-3333-333333333333"
	other := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	rows := make([]stitchProjectCandidate, 0, n+1)
	for i := 0; i < n; i++ {
		video := other
		if i%5 == 0 {
			video = target
		}
		rows = append(rows, stitchProjectCandidate{
			ID:        testUUID(fmt.Sprintf("10000000-0000-0000-0000-%012d", i+1)),
			Title:     fmt.Sprintf("p%03d", i),
			UpdatedAt: base.Add(-time.Duration(i) * time.Second),
			Segments:  []byte(fmt.Sprintf(`[{"video_id":"%s","duration":1}]`, video)),
		})
	}
	dup := rows[0]
	dup.Title = "duplicate"
	dup.UpdatedAt = base.Add(-time.Hour)
	rows = append(rows, dup)
	shuffled := append([]stitchProjectCandidate(nil), rows...)
	for i := len(shuffled) - 1; i > 0; i-- {
		j := (i*17 + 3) % (i + 1)
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	}

	seen := map[string]struct{}{}
	var sizes []int
	cursor := ""
	for {
		page, next, total, err := stitchProjectPage(shuffled, nil, stitchProjectFilter{Limit: 50, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if total != n {
			t.Fatalf("total %d", total)
		}
		sizes = append(sizes, len(page))
		for _, row := range page {
			id := row["id"].(string)
			if _, ok := seen[id]; ok {
				t.Fatalf("duplicate id %s", id)
			}
			seen[id] = struct{}{}
			if row["title"] == "duplicate" {
				t.Fatal("older duplicate survived dedupe")
			}
		}
		if next == "" {
			break
		}
		if next == cursor {
			t.Fatal("cursor did not advance")
		}
		cursor = next
		if len(sizes) > 4 {
			t.Fatal("too many pages")
		}
	}
	if len(sizes) != 3 || sizes[0] != 50 || sizes[1] != 50 || sizes[2] != 20 || len(seen) != n {
		t.Fatalf("pages %v unique %d", sizes, len(seen))
	}

	filtered, next, total, err := stitchProjectPage(shuffled, nil, stitchProjectFilter{Limit: 50, VideoID: target})
	if err != nil || total != 24 || next != "" || len(filtered) != 24 {
		t.Fatalf("video filter len %d total %d next %q err %v", len(filtered), total, next, err)
	}
	for _, row := range filtered {
		raw, err := json.Marshal(row["source_video_ids"])
		if err != nil || string(raw) != `["`+target+`"]` {
			t.Fatalf("source videos %s", raw)
		}
	}

	same := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tied := []StitchProjectOrder{
		{UpdatedAt: same, ID: testUUID("00000000-0000-0000-0000-000000000003")},
		{UpdatedAt: same, ID: testUUID("00000000-0000-0000-0000-000000000001")},
		{UpdatedAt: same, ID: testUUID("00000000-0000-0000-0000-000000000002")},
		{UpdatedAt: same.Add(-time.Second), ID: testUUID("00000000-0000-0000-0000-000000000004")},
	}
	var got []string
	cursor = ""
	for range tied {
		indexes, next, total, err := PageStitchProjects(tied, 1, cursor)
		if err != nil || total != len(tied) || len(indexes) != 1 {
			t.Fatalf("tie page %#v total %d err %v", indexes, total, err)
		}
		got = append(got, uuidString(tied[indexes[0]].ID))
		cursor = next
	}
	if cursor != "" || strings.Join(got, ",") != strings.Join([]string{
		uuidString(tied[1].ID), uuidString(tied[2].ID), uuidString(tied[0].ID), uuidString(tied[3].ID),
	}, ",") {
		t.Fatalf("tie order %v next %q", got, cursor)
	}
}

func TestStitchLibraryTemplateUsesKeysetPaging(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "cmd", "web", "templates", "stitch_library.templ"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	start := strings.Index(body, `aria-label="Project pages"`)
	if start < 0 {
		t.Fatal("project page nav missing")
	}
	nav := body[start:]
	end := strings.Index(nav, "</nav>")
	if end < 0 {
		t.Fatal("project page nav is not closed")
	}
	nav = nav[:end]
	if !strings.Contains(nav, "listHref") || !strings.Contains(nav, "NextCursor") || !strings.Contains(body, `q.Set("limit"`) || !strings.Contains(body, `q.Set("cursor"`) {
		t.Fatalf("paging controls are not limit and cursor: %s", nav)
	}
}

func TestStitchLibraryProjectRowIncludesArchived(t *testing.T) {
	page, _, _, err := stitchProjectPage([]stitchProjectCandidate{
		{ID: testUUID("11111111-1111-1111-1111-111111111111"), Title: "Kept", Revision: 1, Archived: true},
		{ID: testUUID("22222222-2222-2222-2222-222222222222"), Title: "Live", Revision: 2},
	}, nil, stitchProjectFilter{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"archived":true`) || !strings.Contains(text, `"archived":false`) {
		t.Fatalf("archived flag missing: %s", text)
	}
}

func TestListStitchProjectsScope(t *testing.T) {
	if err := requireStitchRead(context.Background()); err == nil {
		t.Fatal("missing token was allowed")
	}
	writeOnly := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:write"}})
	if err := requireStitchRead(writeOnly); err == nil {
		t.Fatal("mcp:write was treated as mcp:read")
	}
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	if err := requireStitchRead(read); err != nil {
		t.Fatal(err)
	}
}

func floatPtr(v float64) *float64 { return &v }

func strPtr(v string) *string { return &v }

func assertMoveStitchResult(t *testing.T, result map[string]any, want map[string]any) {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("fields %v", got)
	}
	for key, wantVal := range want {
		gotVal, ok := got[key]
		if !ok {
			t.Fatalf("missing %s in %s", key, raw)
		}
		if wantVal == nil {
			if gotVal != nil {
				t.Fatalf("%s = %#v, want null", key, gotVal)
			}
			continue
		}
		if gotVal != wantVal {
			t.Fatalf("%s = %#v, want %#v", key, gotVal, wantVal)
		}
	}
}
