//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAgentYouTubeRecovery(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project, _ := stitchRenderWireTestDB(t, ctx)
	old, latest := uuid.NewString(), uuid.NewString()
	for _, id := range []string{old, latest} {
		if _, err := dbc.Exec(ctx, "INSERT INTO stitch_jobs(id,created_by,project_id,title,status,file_path) VALUES($1,$2,$3,'recovery','ready','/exports/ready.mp4')", id, owner, project); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, "UPDATE stitch_jobs SET superseded_at=now() WHERE id=$1", old); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, "INSERT INTO youtube_uploads(export_kind,export_id,project_id,status,file_size_bytes,file_modified_at_ns,updated_at) VALUES('stitch',$1,$2,'unknown',16,1,now())", old, project); err != nil {
		t.Fatal(err)
	}
	token := &db.APIToken{UserID: owner, Scopes: []string{"mcp:write"}}
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(c context.Context, m string, r mcpsdk.Request) (mcpsdk.Result, error) {
			return next(withToken(c, token), m, r)
		}
	})
	registerYouTubePublishTool(srv, dbc)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(wantError bool) {
		t.Helper()
		r, e := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "authorize_youtube_upload_recovery", Arguments: map[string]any{"project_id": project.String(), "reason": "Checked prior attempt; no accepted video"}})
		if e != nil || r.IsError != wantError {
			t.Fatalf("result=%+v error=%v", r, e)
		}
		if !wantError {
			var result map[string]any
			if err := json.Unmarshal([]byte(r.Content[0].(*mcpsdk.TextContent).Text), &result); err != nil {
				t.Fatal(err)
			}
			if result["authorized_export_id"] != latest || result["allowed_action"] != "publish_export_to_youtube" || result["published"] != false {
				t.Fatalf("wrong recovery target: %v", result)
			}
		}
	}
	token.Scopes = []string{"mcp:read"}
	call(true)
	token.Scopes = []string{"mcp:write"}
	token.UserID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
	call(true)
	token.UserID = owner
	call(false)
	call(false)
	row, err := dbc.Queries(ctx).GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "stitch", ExportID: pgtype.UUID{Bytes: uuid.MustParse(old), Valid: true}})
	if err != nil || row.ReconcileAuthorizedBy != owner || row.ReconcileConsumedAt.Valid || row.Status != "unknown" {
		t.Fatalf("authorization=%+v %v", row, err)
	}
	var n int
	if err := dbc.QueryRow(ctx, "SELECT count(*) FROM youtube_uploads WHERE export_id=$1", latest).Scan(&n); err != nil || n != 0 {
		t.Fatalf("authorization started transfer: %d %v", n, err)
	}
	if _, err := dbc.Exec(ctx, "UPDATE youtube_uploads SET reconcile_authorized_at=NULL,status='uploading',updated_at=now() WHERE export_id=$1", old); err != nil {
		t.Fatal(err)
	}
	call(true)
	if _, err := dbc.Exec(ctx, "UPDATE youtube_uploads SET status='unknown',youtube_video_id='accepted-id' WHERE export_id=$1", old); err != nil {
		t.Fatal(err)
	}
	call(true)
}
