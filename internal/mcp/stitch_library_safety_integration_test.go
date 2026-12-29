//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestUpdateStitchMetadataReturnsRevisionAndTimestamp(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project, _ := stitchRenderWireTestDB(t, ctx)
	snap, err := stitch.NewStore(dbc).Get(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}
	description := "metadata-only fixture"
	result, _, err := updateStitchProjectMCP(dbc)(withToken(ctx, &db.APIToken{UserID: owner, Scopes: []string{"mcp:write"}}), nil, &updateStitchProjectArgs{
		ProjectID: project.String(), Description: &description,
	})
	if err != nil || result.IsError {
		t.Fatalf("update metadata: err=%v result=%+v", err, result)
	}
	var response map[string]any
	if err = json.Unmarshal([]byte(result.Content[0].(*mcpsdk.TextContent).Text), &response); err != nil {
		t.Fatal(err)
	}
	if response["revision"] != float64(snap.Revision) || response["revision_unchanged"] != true {
		t.Fatalf("metadata response did not report unchanged revision: %#v", response)
	}
	stamp, ok := response["metadata_updated_at"].(string)
	if !ok {
		t.Fatalf("metadata_updated_at missing or not a timestamp: %#v", response)
	}
	if _, err = time.Parse(time.RFC3339Nano, stamp); err != nil {
		t.Fatalf("invalid metadata_updated_at %q: %v", stamp, err)
	}
	after, err := stitch.NewStore(dbc).Get(ctx, owner, project)
	if err != nil || after.Revision != snap.Revision || after.Description != description {
		t.Fatalf("metadata update changed revision or missed data: before=%d after=%d description=%q err=%v", snap.Revision, after.Revision, after.Description, err)
	}
}

func TestDeleteClipsAndStitchProjectOrphanSafety(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project, video := stitchRenderWireTestDB(t, ctx)
	otherOwner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, otherOwner, otherOwner.String(), otherOwner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'clip delete fixture')`, video, "clip-delete-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}
	clipID := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	used, freeOne, freeTwo, foreign, shared := clipID(), clipID(), clipID(), clipID(), clipID()
	addClip := func(id, createdBy pgtype.UUID) {
		t.Helper()
		if _, err := dbc.Exec(ctx, `INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,2,2,$3,'fixture')`, id, video, createdBy); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []pgtype.UUID{used, freeOne, freeTwo, shared} {
		addClip(id, owner)
	}
	addClip(foreign, otherOwner)
	setProjectClips := func(id pgtype.UUID, clips ...pgtype.UUID) {
		t.Helper()
		segments := make([]map[string]string, 0, len(clips))
		for _, clip := range clips {
			segments = append(segments, map[string]string{"type": "clip", "clip_id": clip.String()})
		}
		raw, _ := json.Marshal(segments)
		if _, err := dbc.Exec(ctx, `UPDATE stitch_projects SET segments=$2::jsonb, document=jsonb_build_object('version',1,'segments',$2::jsonb), legacy_snapshot=$2::jsonb WHERE id=$1`, id, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	setProjectClips(project, used)

	writeCtx := withToken(ctx, &db.APIToken{UserID: owner, Scopes: []string{"mcp:write"}})
	readJSON := func(result *mcpsdk.CallToolResult, _ any, err error) map[string]any {
		t.Helper()
		if err != nil || result == nil || result.IsError {
			t.Fatalf("tool call: err=%v result=%+v", err, result)
		}
		var decoded map[string]any
		if err = json.Unmarshal([]byte(result.Content[0].(*mcpsdk.TextContent).Text), &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	response := readJSON(deleteClipsMCP(dbc)(writeCtx, nil, &deleteClipsArgs{IDs: []string{freeOne.String(), freeTwo.String()}, DryRun: true}))
	if response["status"] != "would_delete" || response["count"] != float64(2) || response["wrote"] != false {
		t.Fatalf("dry-run did not list exact orphan clips: %#v", response)
	}
	var listed []string
	if raw, _ := json.Marshal(response["ids"]); json.Unmarshal(raw, &listed) != nil || len(listed) != 2 {
		t.Fatalf("dry-run ids=%#v", response["ids"])
	}
	for _, id := range []pgtype.UUID{freeOne, freeTwo} {
		var exists bool
		if err := dbc.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clips WHERE id=$1)`, id).Scan(&exists); err != nil || !exists {
			t.Fatalf("dry-run changed clip %s: exists=%v err=%v", id, exists, err)
		}
	}
	if _, _, err := deleteClipsMCP(dbc)(writeCtx, nil, &deleteClipsArgs{IDs: []string{freeOne.String(), used.String()}, ConfirmToken: "delete"}); err == nil || !strings.Contains(err.Error(), "referenced") {
		t.Fatalf("referenced batch was not refused: %v", err)
	}
	for _, id := range []pgtype.UUID{freeOne, used} {
		var exists bool
		if err := dbc.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clips WHERE id=$1)`, id).Scan(&exists); err != nil || !exists {
			t.Fatalf("refused batch partially deleted clip %s: exists=%v err=%v", id, exists, err)
		}
	}
	deleted := readJSON(deleteClipsMCP(dbc)(writeCtx, nil, &deleteClipsArgs{IDs: []string{freeOne.String(), freeTwo.String()}, ConfirmToken: "delete"}))
	if deleted["status"] != "deleted" || deleted["count"] != float64(2) || deleted["wrote"] != true {
		t.Fatalf("orphan batch delete: %#v", deleted)
	}
	if _, _, err := deleteClipsMCP(dbc)(writeCtx, nil, &deleteClipsArgs{IDs: []string{foreign.String()}, ConfirmToken: "delete"}); err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Fatalf("foreign clip was not refused: %v", err)
	}

	projectDelete := deleteStitchProjectMCP(dbc)
	readJSON(projectDelete(writeCtx, nil, &stitchProjectConfirmArgs{ProjectID: project.String(), Confirm: true}))
	var remains bool
	if err := dbc.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clips WHERE id=$1)`, used).Scan(&remains); err != nil || !remains {
		t.Fatalf("default project delete removed clip: exists=%v err=%v", remains, err)
	}

	newProject := func(clips ...pgtype.UUID) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,segments,document,legacy_snapshot) VALUES($1,$2,'delete fixture','[]','{}','[]')`, id, owner); err != nil {
			t.Fatal(err)
		}
		setProjectClips(id, clips...)
		return id
	}
	firstProject, secondProject := newProject(shared), newProject(shared)
	readJSON(projectDelete(writeCtx, nil, &stitchProjectConfirmArgs{ProjectID: firstProject.String(), Confirm: true, DeleteOrphanClips: true}))
	if err := dbc.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clips WHERE id=$1)`, shared).Scan(&remains); err != nil || !remains {
		t.Fatalf("clip shared with a remaining project was deleted: exists=%v err=%v", remains, err)
	}
	readJSON(projectDelete(writeCtx, nil, &stitchProjectConfirmArgs{ProjectID: secondProject.String(), Confirm: true, DeleteOrphanClips: true}))
	if err := dbc.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clips WHERE id=$1)`, shared).Scan(&remains); err != nil || remains {
		t.Fatalf("orphan opt-in did not delete unreferenced clip: exists=%v err=%v", remains, err)
	}
}
