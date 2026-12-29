//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestStudioLibraryOwnershipTenantAndPagination(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	owner, other := insertCreatorTestUser(t, dbc), insertCreatorTestUser(t, dbc)
	ownVideo := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 1, 1)
	foreignVideo := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 1, 1)
	foreignTenant := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, "UPDATE videos SET tenant_id=$1 WHERE id=$2", foreignTenant, foreignVideo); err != nil {
		t.Fatal(err)
	}
	addClip := func(video, user pgtype.UUID) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, "INSERT INTO clips(id,video_id,created_by,start_ts,end_ts,duration,title) VALUES($1,$2,$3,0,10,10,'Fixture clip')", id, video, user); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for i := 0; i < 31; i++ {
		addClip(ownVideo, owner)
	}
	addClip(ownVideo, other)
	addClip(foreignVideo, owner)
	q := dbc.Queries(ctx)
	args := &db.ListStudioClipsParams{OwnerID: owner, TenantID: db.OSSTenant(), PageLimit: 30}
	first, err := q.ListStudioClips(ctx, args)
	if err != nil || len(first) != 30 {
		t.Fatalf("first page=%d: %v", len(first), err)
	}
	args.PageOffset = 30
	second, err := q.ListStudioClips(ctx, args)
	if err != nil || len(second) != 1 {
		t.Fatalf("second page=%d: %v", len(second), err)
	}
	if second[0].VideoID != ownVideo {
		t.Fatal("foreign tenant clip leaked")
	}
	clip := first[0].ID
	if _, err := dbc.Exec(ctx, "INSERT INTO clip_exports(clip_id,created_by,file_path,status) VALUES($1,$2,'fixture-only','ready'),($1,$3,'fixture-only','ready')", clip, owner, other); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, "INSERT INTO stitch_jobs(created_by,title) VALUES($1,'Own stitch'),($2,'Other stitch')", owner, other); err != nil {
		t.Fatal(err)
	}
	exports, err := q.ListStudioExports(ctx, &db.ListStudioExportsParams{OwnerID: owner, TenantID: db.OSSTenant(), PageLimit: 30})
	if err != nil || len(exports) != 2 {
		t.Fatalf("own exports=%d: %v", len(exports), err)
	}
	kinds := map[string]bool{}
	for _, row := range exports {
		kinds[row.Kind] = true
	}
	if !kinds["clip"] || !kinds["stitch"] {
		t.Fatal("exports omitted a supported kind")
	}
}
