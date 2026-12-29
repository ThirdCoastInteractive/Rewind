//go:build integration

package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAgentWithdrawsOwnPendingReview(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project, _ := stitchRenderWireTestDB(t, ctx)
	editor := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, editor, editor.String(), editor.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_project_grants(project_id,user_id,role) VALUES($1,$2,'editor')`, project, editor); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET review_status='review', review_marked_at=now(), review_marked_by=$2, review_note='Check the crop', review_note_version=3 WHERE id=$1`, project, editor); err != nil {
		t.Fatal(err)
	}
	writeAs := func(user pgtype.UUID) context.Context {
		return withToken(ctx, &db.APIToken{UserID: user, Scopes: []string{"mcp:write"}})
	}
	args := &stitchProjectIDArgs{ProjectID: project.String()}
	withdraw := returnStitchFromReview(dbc)
	if _, _, err := withdraw(writeAs(owner), nil, args); err == nil || !strings.Contains(err.Error(), "own pending") {
		t.Fatalf("non-submitter withdrawal: %v", err)
	}
	for _, dryRun := range []bool{true, false} {
		ok, err := dbc.Queries(ctx).ArchiveStitchProjectForAgent(ctx, &db.ArchiveStitchProjectForAgentParams{ID: project, CreatedBy: owner, DryRun: dryRun})
		if err != nil || ok {
			t.Fatalf("archive while in review (dry run %v): %v, %v", dryRun, ok, err)
		}
	}
	if _, err := deleteStitchProjectAndOrphans(ctx, dbc, owner, project, false); err == nil || !strings.Contains(err.Error(), "in review") {
		t.Fatalf("delete while in review: %v", err)
	}
	if _, _, err := withdraw(writeAs(editor), nil, args); err != nil {
		t.Fatal(err)
	}
	row, err := dbc.Queries(ctx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{ID: project, UserID: editor})
	if err != nil || row.ReviewStatus != "" || row.ReviewNote != "Check the crop" || row.ReviewNoteVersion != 3 || row.Archived {
		t.Fatalf("withdrawal changed review feedback or failed to restore working: %+v, %v", row, err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET title='Updated crop' WHERE id=$1`, project); err != nil {
		t.Fatalf("edit after withdrawal: %v", err)
	}
	if ok, err := dbc.Queries(ctx).ArchiveStitchProjectForAgent(ctx, &db.ArchiveStitchProjectForAgentParams{ID: project, CreatedBy: owner, DryRun: true}); err != nil || !ok {
		t.Fatalf("working draft archive preview: %v, %v", ok, err)
	}
	if _, err = dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET review_status='upload', upload_ready_revision=revision, review_marked_by=$2 WHERE id=$1`, project, editor); err != nil {
		t.Fatal(err)
	}
	if _, _, err := withdraw(writeAs(editor), nil, args); err == nil || !strings.Contains(err.Error(), "own pending") {
		t.Fatalf("withdrawal after approval: %v", err)
	}
}
