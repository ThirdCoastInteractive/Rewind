//go:build integration

package integration

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchReviewApprovalQueuesOwnerExportForSharedReviewer(t *testing.T) {
	d, owner, project := openStitchTest(t)
	_, reviewer, _ := openStitchTest(t)
	ctx := context.Background()
	store := stitch.NewStore(d)
	snapshot, err := store.Enable(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.Commit(ctx, owner, project, snapshot.Revision, "review-fixture-title", stitch.Actor{Kind: "user", ID: owner.String()}, "Add review fixture", []stitch.Operation{
		{Type: "insert_segment", Segment: &stitch.Segment{Type: "title", DurationUS: 1_000_000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cover := uuid.New()
	var artwork bytes.Buffer
	if err = png.Encode(&artwork, image.NewRGBA(image.Rect(0, 0, 1280, 720))); err != nil {
		t.Fatal(err)
	}
	asset, err := store.AddAsset(ctx, owner, project, &artwork, "cover.png", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec(ctx, "INSERT INTO stitch_thumbnails(id,project_id,size_preset,spec,rev,status,author_kind,author_id,last_editor_kind,asset_id) VALUES($1,$2,'long','{}',1,'rendered','human',$3,'human',$4)", cover, project, owner, asset.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Exec(ctx, "UPDATE stitch_projects SET thumbnail_id=$2 WHERE id=$1", project, cover); err != nil {
		t.Fatal(err)
	}
	if _, err = stitch.ApplyReview(ctx, d.Queries(ctx), project, owner, stitch.ActionMarkReview); err != nil {
		t.Fatal(err)
	}
	sm := auth.NewSessionManager("disposable-review-approval-fixture")
	e := echo.New()
	e.POST("/api/stitch/projects/:id/ready-for-upload", content.HandleStitchReadyForUpload(sm, d))
	version, err := stitch.ReviewVersion(ctx, d.Queries(ctx), project, result.Revision)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"", "stale", version, version} {
		req := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+project.String()+"/ready-for-upload?review_version="+token, nil)
		cookies := httptest.NewRecorder()
		if err = sm.SaveSession(cookies, req, reviewer.String(), reviewer.String(), auth.AccessUser); err != nil {
			t.Fatal(err)
		}
		for _, cookie := range cookies.Result().Cookies() {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		e.ServeHTTP(res, req)
		if token != version {
			if res.Code != http.StatusConflict {
				t.Fatalf("stale approval status %d: %s", res.Code, res.Body.String())
			}
			continue
		}
		if res.Code != http.StatusSeeOther {
			t.Fatalf("approval status %d: %s", res.Code, res.Body.String())
		}
	}
	var status string
	if err = d.QueryRow(ctx, "SELECT review_status FROM stitch_projects WHERE id=$1", project).Scan(&status); err != nil || status != stitch.ReviewUpload {
		t.Fatalf("review status=%q err=%v", status, err)
	}
	var jobs int
	if err = d.QueryRow(ctx, "SELECT count(*) FROM stitch_jobs WHERE project_id=$1 AND created_by=$2 AND project_revision=$3 AND render_kind='export'", project, owner, result.Revision).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("review should queue exactly one current owner export: jobs=%d err=%v", jobs, err)
	}
}
