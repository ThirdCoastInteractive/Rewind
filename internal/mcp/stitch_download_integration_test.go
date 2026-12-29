//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
	"time"
)

func TestGetExportDownloadEditorGrant(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project, _ := stitchRenderWireTestDB(t, ctx)
	t.Setenv("SESSION_SECRET", "download-tool-test")
	t.Setenv("BASE_URL", "https://rewind.example")
	editor := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	stranger := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	for _, u := range []pgtype.UUID{editor, stranger} {
		if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, u, u.String(), u.String()+"@test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := dbc.Queries(ctx).InsertStitchEditorGrant(ctx, &db.InsertStitchEditorGrantParams{ProjectID: project, UserID: editor}); err != nil {
		t.Fatal(err)
	}
	exportRoot := filepath.Join(t.TempDir(), "exports")
	if err := os.MkdirAll(exportRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXPORTS_DIR", exportRoot)
	file := filepath.Join(exportRoot, "export.mp4")
	if err := os.WriteFile(file, []byte("export bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,render_kind,status,file_path,title,segments) VALUES($1,$2,$3,'export','ready',$4,'Tool fixture','[]')`, id, owner, project, file); err != nil {
		t.Fatal(err)
	}
	call := getExportDownloadMCP(dbc)
	args := &stitchRenderStatusArgs{ProjectID: project.String(), JobID: id.String()}
	response, _, err := call(withToken(ctx, &db.APIToken{UserID: editor, Scopes: []string{"mcp:read"}}), nil, args)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		URL     string `json:"url"`
		Expires int64  `json:"expires_at"`
		MIME    string `json:"mime"`
		Bytes   int64  `json:"bytes"`
	}
	if err = json.Unmarshal([]byte(response.Content[0].(*mcpsdk.TextContent).Text), &got); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "rewind.example" || got.MIME != "video/mp4" || got.Bytes != 12 || got.Expires <= time.Now().Unix() {
		t.Fatalf("wrong download metadata: %+v", got)
	}
	if !ValidStitchDownloadSignature(id.String(), "export", u.Query().Get("exp"), u.Query().Get("sig"), time.Now()) {
		t.Fatal("tool returned invalid signature")
	}
	if _, _, err = call(withToken(ctx, &db.APIToken{UserID: stranger}), nil, args); err == nil {
		t.Fatal("unrelated token received a download capability")
	}
	args.ProjectID = uuid.NewString()
	if _, _, err = call(withToken(ctx, &db.APIToken{UserID: editor}), nil, args); err == nil {
		t.Fatal("wrong project accepted")
	}
}

func TestYouTubeExportEditorVisibilityAccess(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project, _ := stitchRenderWireTestDB(t, ctx)
	editor := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	stranger := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	for _, u := range []pgtype.UUID{editor, stranger} {
		if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, u, u.String(), u.String()+"@test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := dbc.Queries(ctx).InsertStitchEditorGrant(ctx, &db.InsertStitchEditorGrantParams{ProjectID: project, UserID: editor}); err != nil {
		t.Fatal(err)
	}
	exportRoot := filepath.Join(t.TempDir(), "exports")
	if err := os.MkdirAll(exportRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXPORTS_DIR", exportRoot)
	file := filepath.Join(exportRoot, "export.mp4")
	if err := os.WriteFile(file, []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,render_kind,status,file_path,title,segments) VALUES($1,$2,$3,'export','ready',$4,'Private fixture','[]')`, id, owner, project, file); err != nil {
		t.Fatal(err)
	}
	call := publishExportToYouTube(dbc)
	args := &publishExportArgs{ExportID: id.String(), Privacy: "private", Description: "A show discussion", Tags: []string{"show"}}
	editorCtx := withToken(ctx, &db.APIToken{UserID: editor, Scopes: []string{"mcp:write"}})
	response, _, err := call(editorCtx, nil, args)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = json.Unmarshal([]byte(response.Content[0].(*mcpsdk.TextContent).Text), &got); err != nil {
		t.Fatal(err)
	}
	if got["state"] != "needs_slot" || got["published"] != false {
		t.Fatalf("private editor did not reach the calendar policy: %#v", got)
	}
	for _, visibility := range []string{"unlisted", "public", "scheduled"} {
		args.Privacy = visibility
		args.PublishAt = ""
		if visibility == "scheduled" {
			args.PublishAt = time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
		}
		response, _, err = call(editorCtx, nil, args)
		if err != nil {
			t.Fatalf("authorized editor could not request %s visibility: %v", visibility, err)
		}
		if err = json.Unmarshal([]byte(response.Content[0].(*mcpsdk.TextContent).Text), &got); err != nil {
			t.Fatal(err)
		}
		if got["state"] != "needs_slot" || got["published"] != false {
			t.Fatalf("%s upload did not stop safely at the calendar policy: %#v", visibility, got)
		}
	}
	args.Privacy = "private"
	args.PublishAt = ""
	if _, _, err = call(withToken(ctx, &db.APIToken{UserID: stranger, Scopes: []string{"mcp:write"}}), nil, args); err == nil {
		t.Fatal("unrelated token accepted")
	}
}
