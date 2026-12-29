//go:build integration

package youtube

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestScheduledUploadLoadsRequiredProjectMetadata(t *testing.T) {
	ctx := t.Context()
	dbc, owner, project := youtubeTrackingTestDB(t, ctx)
	export := Export{Kind: "stitch", ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, CreatedBy: owner, ProjectID: project}
	_, err := PublishScheduledExport(ctx, dbc, Client{}, export, false)
	if err == nil || !strings.Contains(err.Error(), "description") || !strings.Contains(err.Error(), "tags") {
		t.Fatalf("empty saved packaging must block scheduled upload: %v", err)
	}
	if _, err := dbc.Exec(ctx, "UPDATE stitch_projects SET description='The saved show description', tags=ARRAY['show','discussion'] WHERE id=$1", project); err != nil {
		t.Fatal(err)
	}
	result, err := PublishScheduledExport(ctx, dbc, Client{}, export, false)
	if err != nil || result["state"] != StateNeedsSlot {
		t.Fatalf("saved title, description and tags should pass metadata validation and reach calendar check: %v, %v", result, err)
	}
	var count int
	if err := dbc.QueryRow(ctx, "SELECT count(*) FROM youtube_uploads WHERE project_id=$1", project).Scan(&count); err != nil || count != 0 {
		t.Fatalf("validation created an upload claim: count %d, %v", count, err)
	}
}
