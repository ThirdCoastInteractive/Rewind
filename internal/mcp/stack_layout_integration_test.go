//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestSourceLayoutLegacyRowsAreUnverifiedAndClearIsIdempotent(t *testing.T) {
	ctx := context.Background()
	dbc := exportQueueIntegrationDB(t, ctx)
	owner := uuid.New()
	videoID := uuid.New()
	tenant := uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,$2,$3,'fixture',true,'user')`, owner, owner.String(), owner.String()+"@integration.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,tenant_id) VALUES($1,$2,$3,'layout fixture',$4)`, videoID, "https://example.test/"+videoID.String(), owner, tenant); err != nil {
		t.Fatal(err)
	}
	layout := stitch.TeaserLayout{
		Mode:  stitch.TeaserLayoutTwoSpeakers,
		Split: "50/50",
		Fit:   "contain",
		Crops: []stitch.TeaserCrop{{Name: "screen", Width: 1, Height: .5}, {Name: "host", Y: .5, Width: 1, Height: .5}},
	}
	raw, err := json.Marshal(layout)
	if err != nil {
		t.Fatal(err)
	}
	videoUUID := pgtype.UUID{Bytes: videoID, Valid: true}
	// This is the shape of a pre-migration saved layout: its new flag defaults false.
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_source_layouts(video_id,layout,confident) VALUES($1,$2,true)`, videoID, raw); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := confidentSourceLayout(ctx, dbc, videoUUID); err != nil || ok {
		t.Fatalf("legacy confident row must not be reused: ok=%v err=%v", ok, err)
	}
	if err := dbc.Queries(ctx).UpsertStitchSourceLayout(ctx, &db.UpsertStitchSourceLayoutParams{
		VideoID: videoUUID, Layout: raw, Confident: true, FaceVerified: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := confidentSourceLayout(ctx, dbc, videoUUID); err != nil || !ok {
		t.Fatalf("face-verified row should be reusable: ok=%v err=%v", ok, err)
	}
	clearCtx := withToken(ctx, &db.APIToken{UserID: pgtype.UUID{Bytes: owner, Valid: true}, Scopes: []string{"mcp:write"}})
	call := clearSourceLayout(dbc)
	foreignCtx := plugin.WithTenantScope(clearCtx, uuid.NewString(), true)
	if _, _, err := call(foreignCtx, nil, &clearSourceLayoutArgs{VideoID: videoID.String()}); err == nil {
		t.Fatal("scoped MCP token cleared a video outside its workspace")
	}
	result, _, err := call(clearCtx, nil, &clearSourceLayoutArgs{VideoID: videoID.String()})
	if err != nil || result == nil || result.IsError {
		t.Fatalf("clear source layout: result=%#v err=%v", result, err)
	}
	result, _, err = call(clearCtx, nil, &clearSourceLayoutArgs{VideoID: videoID.String()})
	if err != nil || result == nil || result.IsError {
		t.Fatalf("idempotent clear: result=%#v err=%v", result, err)
	}
	if _, ok, err := confidentSourceLayout(ctx, dbc, videoUUID); err != nil || ok {
		t.Fatalf("cleared layout remained reusable: ok=%v err=%v", ok, err)
	}
	if err := persistSuggestedSourceLayout(ctx, dbc, videoUUID, stitch.StackProposal{Layout: layout, Confident: true}, vision.Prediction{}, 1000, 1000); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_source_layouts WHERE video_id=$1`, videoID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("no-face proposal saved %d source layout rows", rows)
	}
}

func TestFaceVerificationMigrationOnlyDeletesTargetLayout(t *testing.T) {
	ctx := context.Background()
	dbc := exportQueueIntegrationDB(t, ctx)
	var schema string
	if err := dbc.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	goose.SetTableName(schema + ".goose_db_version")
	defer goose.SetTableName("goose_db_version")
	stdDB := stdlib.OpenDBFromPool(dbc.Pool)
	defer stdDB.Close()
	if err := goose.DownToContext(ctx, stdDB, "sql/migrations", 176); err != nil {
		t.Fatalf("roll back isolated migration 177: %v", err)
	}
	owner := uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,$2,$3,'fixture',true,'user')`, owner, owner.String(), owner.String()+"@migration.test"); err != nil {
		t.Fatal(err)
	}
	target := uuid.MustParse("b0c659b4-f799-5856-bde0-16f29eac9636")
	other := uuid.New()
	for _, id := range []uuid.UUID{target, other} {
		if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'migration layout fixture')`, id, "https://example.test/"+id.String(), owner); err != nil {
			t.Fatal(err)
		}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_source_layouts(video_id,layout,confident) VALUES($1,'{}',true)`, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := goose.UpToContext(ctx, stdDB, "sql/migrations", 177); err != nil {
		t.Fatalf("apply isolated migration 177: %v", err)
	}
	var targetCount, otherCount int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_source_layouts WHERE video_id=$1`, target).Scan(&targetCount); err != nil {
		t.Fatal(err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_source_layouts WHERE video_id=$1 AND face_verified=false`, other).Scan(&otherCount); err != nil {
		t.Fatal(err)
	}
	if targetCount != 0 || otherCount != 1 {
		t.Fatalf("migration target deletion/legacy preservation: target rows=%d other unverified rows=%d", targetCount, otherCount)
	}
}
