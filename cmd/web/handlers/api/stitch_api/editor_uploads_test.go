package stitch_api

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchRenderJobsSignatureChangesWhenOnlyUploadChanges(t *testing.T) {
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	jobs := []stitch.RenderJob{{ID: id, Status: "ready", Progress: 100}}
	before := stitchRenderJobsSignature(jobs, nil)
	deletedAt := time.Unix(1, 0)
	uploads := map[string]templates.YouTubeUploadView{
		id.String(): {Kind: "stitch", ExportID: id.String(), Status: "uploaded", VideoID: "video", FileDeletedAt: &deletedAt},
	}
	after := stitchRenderJobsSignature(jobs, uploads)
	if before == after {
		t.Fatal("upload-only update must dirty the export-list signature")
	}
}
