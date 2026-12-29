//go:build integration

package integration

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/internal/db"
	rewindmcp "thirdcoast.systems/rewind/internal/mcp"
	"time"
)

func TestStitchExportDownloadGrantAndSignatures(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := stitchRenderDedupeDB(t, ctx)
	t.Setenv("SESSION_SECRET", "export-capability-test")
	editor := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	stranger := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	for _, u := range []pgtype.UUID{editor, stranger} {
		if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, u, u.String(), u.String()+"@test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := dbc.Queries(ctx).InsertStitchEditorGrant(ctx, &db.InsertStitchEditorGrantParams{ProjectID: project, UserID: editor}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []pgtype.UUID{editor, stranger} {
		if _, err := dbc.Exec(ctx, `INSERT INTO api_tokens(user_id,token_hash,scopes) VALUES($1,$2,ARRAY['mcp:read'])`, u, rewindmcp.HashToken(u.String())); err != nil {
			t.Fatal(err)
		}
	}
	payload := []byte("finished export content")
	sm := auth.NewSessionManager("export-capability-test")
	e := echo.New()
	e.Match([]string{"GET", "HEAD"}, "/api/stitch/:id/stream", stitch_api.HandleStitchStream(sm, dbc))
	e.Match([]string{"GET", "HEAD"}, "/api/stitch/:id/download", stitch_api.HandleStitchDownload(sm, dbc))
	for _, kind := range []string{"export", "preview"} {
		t.Run(kind, func(t *testing.T) {
			id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
			file := filepath.Join(t.TempDir(), "result.mp4")
			if err := os.WriteFile(file, payload, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,render_kind,status,file_path,title,segments,document_snapshot) VALUES($1,$2,$3,$4,'ready',$5,'Download fixture','[]','{}')`, id, owner, project, kind, file); err != nil {
				t.Fatal(err)
			}
			request := func(method, target, token, rangeHeader string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, target, nil)
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				if rangeHeader != "" {
					req.Header.Set("Range", rangeHeader)
				}
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)
				return rec
			}
			for _, action := range []string{"stream", "download"} {
				signed, err := rewindmcp.SignStitchAssetURL(id.String(), kind, time.Now())
				if action == "download" {
					signed, err = rewindmcp.SignStitchDownloadURL(id.String(), kind, time.Now())
				}
				if err != nil {
					t.Fatal(err)
				}
				if rec := request("HEAD", signed, "", ""); rec.Code != 200 || rec.Header().Get("Content-Type") != "video/mp4" || rec.Body.Len() != 0 {
					t.Fatalf("signed HEAD %s: %d %v", action, rec.Code, rec.Header())
				}
				if rec := request("GET", signed, "", "bytes=0-3"); rec.Code != 206 || rec.Body.String() != string(payload[:4]) {
					t.Fatalf("signed Range %s: %d %s", action, rec.Code, rec.Body.String())
				}
				if rec := request("GET", signed+"x", "", ""); rec.Code != 401 {
					t.Fatalf("tampered %s: %d", action, rec.Code)
				}
				expired, err := rewindmcp.SignStitchAssetURL(id.String(), kind, time.Now().Add(-2*time.Hour))
				if action == "download" {
					expired, err = rewindmcp.SignStitchDownloadURL(id.String(), kind, time.Now().Add(-2*time.Hour))
				}
				if err != nil {
					t.Fatal(err)
				}
				if rec := request("GET", expired, "", ""); rec.Code != 401 {
					t.Fatalf("expired %s: %d", action, rec.Code)
				}
				otherAction := "download"
				if action == "download" {
					otherAction = "stream"
				}
				if rec := request("GET", strings.Replace(signed, "/"+action+"?", "/"+otherAction+"?", 1), "", ""); rec.Code != 401 {
					t.Fatalf("cross-path signature: %d", rec.Code)
				}
				path := "/api/stitch/" + id.String() + "/" + action
				if rec := request("GET", path, editor.String(), ""); rec.Code != 200 {
					t.Fatalf("editor bearer %s: %d %s", action, rec.Code, rec.Body.String())
				}
				if rec := request("GET", path, stranger.String(), ""); rec.Code != 404 {
					t.Fatalf("stranger bearer %s: %d", action, rec.Code)
				}
			}
			rows, err := dbc.Queries(ctx).ListStudioExports(ctx, &db.ListStudioExportsParams{OwnerID: editor, PageLimit: 30})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, row := range rows {
				if row.ID == id {
					found = true
				}
			}
			if !found {
				t.Fatal("editor export missing from listing")
			}
		})
	}
}
