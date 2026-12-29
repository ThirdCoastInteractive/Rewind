//go:build integration

package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

const youtubeManagementTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestYouTubeVisibilityRequiresAdminOrOwnedTrackedExport(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, youtubeManagementTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	newUser := func(role string) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,$2,$3,'fixture',true,$4)", id, id.String(), id.String()+"@test", role); err != nil {
			t.Fatal(err)
		}
		return id
	}
	owner, editor, unrelated, admin := newUser("user"), newUser("user"), newUser("user"), newUser("admin")
	videoRow := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,'fixture',10)", videoRow, "youtube-management-"+videoRow.String(), owner); err != nil {
		t.Fatal(err)
	}
	clipID, clipExportID := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,10,$3,$4,'fixture')", clipID, videoRow, 10, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO clip_exports(id,clip_id,created_by,file_path,status,size_bytes) VALUES($1,$2,$3,'/fixture.mp4','ready',1)", clipExportID, clipID, owner); err != nil {
		t.Fatal(err)
	}
	clipVideoID := "yt-clip-" + uuid.NewString()
	insertUploadedYouTubeRecord(t, ctx, pool, "clip", clipExportID, uuid.Nil, clipVideoID)

	projectID, stitchID := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'fixture','[]','[]')", projectID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO stitch_project_grants(project_id,user_id,role) VALUES($1,$2,'editor')", projectID, editor); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO stitch_jobs(id,created_by,project_id,title,status,file_path) VALUES($1,$2,$3,'fixture','ready','/fixture.mp4')", stitchID, owner, projectID); err != nil {
		t.Fatal(err)
	}
	stitchVideoID := "yt-stitch-" + uuid.NewString()
	insertUploadedYouTubeRecord(t, ctx, pool, "stitch", stitchID, projectID, stitchVideoID)

	visibilityArgs := func(videoID string) *updateYouTubeVisibilityArgs {
		return &updateYouTubeVisibilityArgs{VideoID: videoID}
	}
	writeContext := func(user pgtype.UUID) context.Context {
		return withToken(ctx, &db.APIToken{UserID: user, Scopes: []string{"mcp:read", "mcp:write"}})
	}
	if err := authorizeYouTubeVideoVisibility(writeContext(owner), dbc, visibilityArgs(clipVideoID)); err != nil {
		t.Fatalf("clip owner denied: %v", err)
	}
	if err := authorizeYouTubeVideoVisibility(writeContext(owner), dbc, visibilityArgs(stitchVideoID)); err != nil {
		t.Fatalf("stitch owner denied: %v", err)
	}
	if err := authorizeYouTubeVideoVisibility(writeContext(editor), dbc, visibilityArgs(stitchVideoID)); err != nil {
		t.Fatalf("project editor denied: %v", err)
	}
	if err := authorizeYouTubeVideoVisibility(writeContext(editor), dbc, visibilityArgs(clipVideoID)); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("unrelated upload accepted: %v", err)
	}
	if err := authorizeYouTubeVideoVisibility(writeContext(unrelated), dbc, visibilityArgs(stitchVideoID)); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("unrelated stitch accepted: %v", err)
	}
	readOnly := withToken(ctx, &db.APIToken{UserID: owner, Scopes: []string{"mcp:read"}})
	if err := authorizeYouTubeVideoVisibility(readOnly, dbc, visibilityArgs(clipVideoID)); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read-only token changed visibility: %v", err)
	}
	if err := authorizeYouTubeVideoVisibility(writeContext(admin), dbc, visibilityArgs("untracked-admin-video")); err != nil {
		t.Fatalf("administrator denied: %v", err)
	}
}

func insertUploadedYouTubeRecord(t *testing.T, ctx context.Context, pool *pgxpool.Pool, kind string, exportID, projectID uuid.UUID, videoID string) {
	t.Helper()
	var project any
	if projectID != uuid.Nil {
		project = projectID
	}
	_, err := pool.Exec(ctx, `INSERT INTO youtube_uploads(export_kind,export_id,project_id,status,youtube_video_id,privacy,uploaded_at,processing_status,file_size_bytes,file_modified_at_ns)
VALUES($1,$2,$3,'uploaded',$4,'private',NOW(),'succeeded',1,0)`, kind, exportID, project, videoID)
	if err != nil {
		t.Fatal(err)
	}
}
