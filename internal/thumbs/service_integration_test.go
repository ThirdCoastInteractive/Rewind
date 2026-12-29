//go:build integration

package thumbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/stitch"
)

const thumbnailTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func thumbnailDB(t *testing.T) (*db.DatabaseConnection, pgtype.UUID, pgtype.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	adminCfg, err := pgxpool.ParseConfig(thumbnailTestDSN)
	if err != nil {
		t.Fatalf("disposable integration database config: %v", err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		t.Fatalf("disposable integration database unavailable: %v", err)
	}
	schema := "thumbs_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA \""+schema+"\""); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(thumbnailTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	var ext string
	if err = admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname),','),'') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&ext); err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + strings.Trim(ext, ",") + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	goose.SetTableName(schema + ".goose_db_version")
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		pool.Close()
		_, _ = admin.Exec(ctx, "DROP SCHEMA \""+schema+"\" CASCADE")
		admin.Close()
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,editor_enabled,document) VALUES($1,$2,'Thumbnail test','[]','[]',true,'{"version":1,"title":"Thumbnail test","fps":30,"width":1920,"height":1080,"segments":[],"captions":[],"overlays":[]}')`, project, owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA \""+schema+"\" CASCADE")
		admin.Close()
	})
	return dbc, owner, project
}

func thumbnailSourceVideo(t *testing.T, ctx context.Context, dbc *db.DatabaseConnection, owner, project pgtype.UUID) string {
	t.Helper()
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,tenant_id) VALUES($1,$2,$3,'thumbnail source',$4)`, video, video.String(), owner, db.OSSTenant()); err != nil {
		t.Fatal(err)
	}
	doc := fmt.Sprintf(`{"version":1,"title":"Thumbnail test","fps":30,"width":1920,"height":1080,"segments":[{"id":"source","type":"clip","video_id":%q,"start_us":0,"source_in_us":0,"duration_us":10000000}],"captions":[],"overlays":[]}`, video.String())
	if _, err := dbc.Exec(ctx, `UPDATE stitch_projects SET document=$1::jsonb WHERE id=$2`, doc, project); err != nil {
		t.Fatal(err)
	}
	return video.String()
}

func TestPostgresCropFocusAloneAndZoomPanClamp(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := thumbnailDB(t)
	actor := Actor{UserID: owner, ActorID: owner, Kind: "human", Name: "tester"}
	// Crop math is isolated from source authorization. The stub renderer below
	// supplies a 1920x1080 frame and this empty source is intentionally omitted
	// from the project document so the test does not depend on workspace media.
	spec := `{"size":[1280,720],"layout":"split","quality":90,"layers":[{"type":"frame","t":2,"box":[0,0,1280,720],"crop":[0,0,960,540],"fit":"cover"}]}`
	svc := NewService(dbc, PosterRenderer{Frames: snapTestFrames{}}, nil)
	thumb, err := svc.Create(ctx, actor, project, CreateInput{Name: "crop focus", Size: "yt", Layout: "split", Spec: []byte(spec)})
	if err != nil {
		t.Fatal(err)
	}
	focus := []any{.75, .5} // JSON-decoded MCP shape; focus alone must recenter the crop.
	thumb, err = svc.CropLayer(ctx, actor, thumb.ID, &thumb.Rev, 0, CropInput{CropFocus: focus})
	if err != nil {
		t.Fatal(err)
	}
	var got poster.Spec
	if err = json.Unmarshal(thumb.Spec, &got); err != nil {
		t.Fatal(err)
	}
	want := []float64{960, 270, 1920, 810}
	for i := range want {
		if got.Layers[0].Crop[i] != want[i] {
			t.Fatalf("focus-only crop=%v want %v", got.Layers[0].Crop, want)
		}
	}
	thumb, err = svc.CropLayer(ctx, actor, thumb.ID, &thumb.Rev, 0, CropInput{CropFocus: []any{0.5, 0.5}, Zoom: 1000, Pan: []float64{5000, -2000}})
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(thumb.Spec, &got); err != nil {
		t.Fatal(err)
	}
	if got.Layers[0].Crop[0] != 1824 || got.Layers[0].Crop[1] != 0 || got.Layers[0].Crop[2] != 1920 || got.Layers[0].Crop[3] != 54 {
		t.Fatalf("zoom/pan crop escaped reference frame bounds: %v", got.Layers[0].Crop)
	}
	thumb, err = svc.PatchLayer(ctx, actor, thumb.ID, &thumb.Rev, 0, LayerPatch{ResetCrop: true})
	if err != nil {
		t.Fatal(err)
	}
	got = poster.Spec{}
	if err = json.Unmarshal(thumb.Spec, &got); err != nil {
		t.Fatal(err)
	}
	if got.Layers[0].Crop != nil || got.Layers[0].CropFocus != nil {
		t.Fatalf("reset crop must clear both explicit and semantic crop state: crop=%v focus=%v", got.Layers[0].Crop, got.Layers[0].CropFocus)
	}
}

func TestPostgresLayoutAndSinglePlacementEditPreserveOtherGeometry(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := thumbnailDB(t)
	actor := Actor{UserID: owner, ActorID: owner, Kind: "human", Name: "tester"}
	// This test covers geometry persistence only; source authorization is
	// intentionally omitted so it remains independent from media fixtures.
	spec, err := poster.BuiltinLayout("split", []int{1280, 720}, "default", "", 1, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(spec)
	svc := NewService(dbc, PosterRenderer{Frames: snapTestFrames{}}, nil)
	thumb, err := svc.Create(ctx, actor, project, CreateInput{Name: "layout", Size: "yt", Layout: "split", Spec: raw})
	if err != nil {
		t.Fatal(err)
	}
	var before poster.Spec
	if err = json.Unmarshal(thumb.Spec, &before); err != nil {
		t.Fatal(err)
	}
	thumb, err = svc.SetLayout(ctx, actor, thumb.ID, &thumb.Rev, "subject_big")
	if err != nil {
		t.Fatal(err)
	}
	var changed poster.Spec
	if err = json.Unmarshal(thumb.Spec, &changed); err != nil {
		t.Fatal(err)
	}
	if changed.Layout != "subject_big" || changed.Layers[0].Box[2] == before.Layers[0].Box[2] {
		t.Fatalf("layout selection did not apply target geometry: before=%v after=%v", before.Layers[0].Box, changed.Layers[0].Box)
	}
	untouched := append([]float64(nil), changed.Layers[1].Box...)
	thumb, err = svc.MoveLayer(ctx, actor, thumb.ID, &thumb.Rev, 0, MoveInput{Place: &poster.Placement{Anchor: "right_panel"}})
	if err != nil {
		t.Fatal(err)
	}
	changed = poster.Spec{}
	if err = json.Unmarshal(thumb.Spec, &changed); err != nil {
		t.Fatal(err)
	}
	for i := range untouched {
		if changed.Layers[1].Box[i] != untouched[i] {
			t.Fatalf("changing one anchor changed another layer: before=%v after=%v", untouched, changed.Layers[1].Box)
		}
	}
	if changed.Layers[0].Place == nil {
		t.Fatal("semantic placement was not saved")
	}
	manual := []float64{33, 44, changed.Layers[0].Box[2], changed.Layers[0].Box[3]}
	thumb, err = svc.MoveLayer(ctx, actor, thumb.ID, &thumb.Rev, 0, MoveInput{Box: manual})
	if err != nil {
		t.Fatal(err)
	}
	changed = poster.Spec{}
	if err = json.Unmarshal(thumb.Spec, &changed); err != nil {
		t.Fatal(err)
	}
	if changed.Layers[0].Place != nil || changed.Layers[0].Box[0] != manual[0] || changed.Layers[0].Box[1] != manual[1] {
		t.Fatalf("manual geometry should clear semantic placement: place=%+v box=%v", changed.Layers[0].Place, changed.Layers[0].Box)
	}
	thumb, err = svc.MoveLayer(ctx, actor, thumb.ID, &thumb.Rev, 0, MoveInput{Place: &poster.Placement{Anchor: "right_panel"}})
	if err != nil {
		t.Fatal(err)
	}
	thumb, err = svc.PatchLayer(ctx, actor, thumb.ID, &thumb.Rev, 0, LayerPatch{ClearPlacement: true})
	if err != nil {
		t.Fatal(err)
	}
	changed = poster.Spec{}
	if err = json.Unmarshal(thumb.Spec, &changed); err != nil {
		t.Fatal(err)
	}
	if changed.Layers[0].Place != nil {
		t.Fatalf("clear placement left semantic anchor: %+v", changed.Layers[0].Place)
	}
}

func TestPostgresThumbnailStyleInheritanceCycleRejected(t *testing.T) {
	ctx := context.Background()
	dbc, owner, _ := thumbnailDB(t)
	svc := NewService(dbc, nil, nil)
	actor := Actor{UserID: owner, ActorID: owner, Kind: "human", Name: "tester"}
	if _, err := svc.SaveStyleForActor(ctx, actor, "cycle-a", "", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveStyleForActor(ctx, actor, "cycle-b", "cycle-a", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveStyleForActor(ctx, actor, "cycle-a", "cycle-b", []byte(`{}`)); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("style inheritance cycle was accepted: %v", err)
	}
}

func TestPostgresUndoRedoStackAndSelectionHistory(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := thumbnailDB(t)
	actor := Actor{UserID: owner, ActorID: owner, Kind: "human", Name: "tester"}
	svc := NewService(dbc, nil, nil)
	raw := json.RawMessage(`{"size":[1280,720],"layout":"split","quality":90,"layers":[]}`)
	row, err := dbc.Queries(ctx).CreateStitchThumbnail(ctx, &db.CreateStitchThumbnailParams{ProjectID: project, Name: "A", SizePreset: "yt", Spec: raw, AuthorKind: "human", AuthorID: owner, AuthorName: "tester"})
	if err != nil {
		t.Fatal(err)
	}
	if err = dbc.Queries(ctx).AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{ThumbnailID: row.ID, Rev: 1, AuthorKind: "human", AuthorID: owner, AuthorName: "tester", Action: "create", Summary: "Created", SpecBefore: []byte(`{}`), SpecAfter: raw}); err != nil {
		t.Fatal(err)
	}
	if _, e := svc.projects.ResolveOwner(ctx, owner, project); e != nil {
		t.Fatalf("project owner: %v", e)
	}
	if _, e := svc.projects.ReadSnapshot(ctx, owner, project); e != nil {
		t.Fatalf("project snapshot: %v", e)
	}
	if _, e := svc.Get(ctx, actor, row.ID); e != nil {
		t.Fatalf("thumbnail get: %v", e)
	}
	edit := func(rev int, q int) {
		t.Helper()
		_, e := svc.Mutate(ctx, actor, row.ID, &rev, "edit", "changed", func(spec map[string]any) error { spec["quality"] = q; return nil })
		if e != nil {
			t.Fatal(e)
		}
	}
	edit(1, 88)
	edit(2, 82)
	for _, rev := range []int{3, 4, 5, 6, 7} {
		var got Thumbnail
		switch rev {
		case 3:
			got, err = svc.Undo(ctx, actor, row.ID, rev)
		case 4:
			got, err = svc.Undo(ctx, actor, row.ID, rev)
		case 5:
			got, err = svc.Redo(ctx, actor, row.ID, rev)
		case 6:
			got, err = svc.Redo(ctx, actor, row.ID, rev)
		case 7:
			got, err = svc.Undo(ctx, actor, row.ID, rev)
		}
		if err != nil {
			t.Fatalf("history operation at rev %d: %v", rev, err)
		}
		var spec map[string]any
		if e := json.Unmarshal(got.Spec, &spec); e != nil {
			t.Fatal(e)
		}
		want := map[int]float64{3: 88, 4: 90, 5: 88, 6: 82, 7: 88}[rev]
		if spec["quality"] != want {
			t.Fatalf("rev %d quality=%v want %v", rev, spec["quality"], want)
		}
	}
	var stale = 6
	if _, err = svc.Mutate(ctx, actor, row.ID, &stale, "edit", "stale", func(map[string]any) error { return nil }); err == nil {
		t.Fatal("stale revision was accepted")
	}
	// A fresh edit after undo invalidates the redo branch.
	rev := 8
	edit(rev, 75)
	if _, err = svc.Redo(ctx, actor, row.ID, 9); err == nil {
		t.Fatal("redo branch survived a new edit")
	}

	// Selection history is independent of the spec and rendered asset metadata.
	assetID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	thumbB := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Exec(ctx, `INSERT INTO stitch_assets(id,project_id,owner_id,hash,path,mime,width,height,size) VALUES($1,$2,$3,$4,'/tmp/thumb.jpg','image/jpeg',1280,720,12)`, assetID, project, owner, fmt.Sprint(uuid.New())); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, `INSERT INTO stitch_thumbnails(id,project_id,name,size_preset,spec,status,asset_id,width,height,bytes,author_kind,author_id,author_name,last_editor_kind) VALUES($1,$2,'B','yt',$3,'rendered',$4,1280,720,12,'human',$5,'tester','human')`, thumbB, project, raw, assetID, owner); err != nil {
		t.Fatal(err)
	}
	if err = dbc.Queries(ctx).AppendThumbnailHistory(ctx, &db.AppendThumbnailHistoryParams{ThumbnailID: thumbB, Rev: 1, AuthorKind: "human", AuthorID: owner, AuthorName: "tester", Action: "create", Summary: "Created", SpecBefore: []byte(`{}`), SpecAfter: raw}); err != nil {
		t.Fatal(err)
	}
	// Use B as the previous selection, then select the original rendered thumbnail.
	if _, err = dbc.Exec(ctx, `UPDATE stitch_thumbnails SET status='rendered',asset_id=$1,width=1280,height=720,bytes=12 WHERE id=$2`, assetID, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, `UPDATE stitch_projects SET thumbnail_id=$1 WHERE id=$2`, thumbB, project); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SetProjectThumbnail(ctx, actor, project, row.ID, 9); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Undo(ctx, actor, row.ID, 10); err != nil {
		t.Fatal(err)
	}
	selected, err := dbc.Queries(ctx).GetProjectThumbnailForUpdate(ctx, &db.GetProjectThumbnailForUpdateParams{ID: project, OwnerID: owner})
	if err != nil || selected != thumbB {
		t.Fatalf("undo selection=%v, err=%v", selected, err)
	}
	asset, err := dbc.Queries(ctx).GetStitchThumbnail(ctx, row.ID)
	if err != nil || asset.Status != "rendered" || asset.AssetID != assetID {
		t.Fatalf("selection undo damaged render metadata: row=%+v err=%v", asset, err)
	}
}

func TestPostgresAccessConcurrentRevisionAndBotProtection(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := thumbnailDB(t)
	svc := NewService(dbc, nil, nil)
	ownerActor := Actor{UserID: owner, ActorID: owner, Kind: "human", Name: "owner"}
	editorID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	outsiderID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	for _, u := range []pgtype.UUID{editorID, outsiderID} {
		if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, u, u.String(), u.String()+"@test"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_project_grants(project_id,user_id,role) VALUES($1,$2,'editor')`, project, editorID); err != nil {
		t.Fatal(err)
	}
	spec := json.RawMessage(`{"size":[1280,720],"layout":"split","quality":90,"layers":[]}`)
	thumb, err := svc.Create(ctx, ownerActor, project, CreateInput{Name: "permissions", Size: "yt", Layout: "split", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	editor := Actor{UserID: editorID, ActorID: editorID, Kind: "human", Name: "editor"}
	if _, err = svc.Get(ctx, editor, thumb.ID); err != nil {
		t.Fatalf("editor denied: %v", err)
	}
	outsider := Actor{UserID: outsiderID, ActorID: outsiderID, Kind: "human", Name: "outsider"}
	if _, err = svc.Get(ctx, outsider, thumb.ID); err == nil {
		t.Fatal("outsider read thumbnail")
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i, value := range []float64{80, 70} {
		wg.Add(1)
		go func(i int, value float64) {
			defer wg.Done()
			<-start
			rev := thumb.Rev
			_, e := svc.Mutate(ctx, []Actor{ownerActor, editor}[i], thumb.ID, &rev, "edit", "race", func(s map[string]any) error { s["quality"] = value; return nil })
			results <- e
		}(i, value)
	}
	close(start)
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for e := range results {
		if e == nil {
			success++
			continue
		}
		if errors.Is(e, ErrConflict) {
			conflict++
			continue
		}
		t.Fatalf("unexpected concurrent edit error: %v", e)
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("same-revision writes success=%d conflicts=%d", success, conflict)
	}
	current, err := svc.Get(ctx, ownerActor, thumb.ID)
	if err != nil {
		t.Fatal(err)
	}
	botID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	bot := Actor{UserID: owner, ActorID: botID, Kind: "bot", Name: "planner-bot"}
	rev := current.Rev
	if _, err = svc.Mutate(ctx, bot, thumb.ID, &rev, "edit", "must be blocked", func(s map[string]any) error { s["quality"] = 65; return nil }); !errors.Is(err, ErrHumanWork) {
		t.Fatalf("bot overwrote human work: %v", err)
	}
	createdByBot, err := svc.Create(ctx, bot, project, CreateInput{Name: "bot authored", Size: "yt", Layout: "split", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx, ownerActor, createdByBot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Author.Kind != "bot" || got.Author.ActorID != botID || got.LastEditor.ActorID != botID {
		t.Fatalf("bot attribution lost: author=%+v last=%+v", got.Author, got.LastEditor)
	}
}

type blockedThumbnailRenderer struct {
	started chan struct{}
	release chan struct{}
}

func (r blockedThumbnailRenderer) Render(ctx context.Context, _ pgtype.UUID, _ json.RawMessage, _ bool) (RenderArtifact, error) {
	close(r.started)
	select {
	case <-r.release:
		return RenderArtifact{JPEG: []byte{0xff, 0xd8, 0xff, 0xd9}, Width: 1280, Height: 720, Quality: 90}, nil
	case <-ctx.Done():
		return RenderArtifact{}, ctx.Err()
	}
}

type testThumbnailAssets struct{ dbc *db.DatabaseConnection }

func (w testThumbnailAssets) AddThumbnailAsset(ctx context.Context, owner, project pgtype.UUID, _ []byte) (pgtype.UUID, error) {
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	_, err := w.dbc.Exec(ctx, `INSERT INTO stitch_assets(id,project_id,owner_id,hash,path,mime,width,height,size) VALUES($1,$2,$3,$4,$5,'image/jpeg',1280,720,4)`, id, project, owner, uuid.NewString(), "/tmp/"+uuid.NewString()+".jpg")
	return id, err
}

func TestPostgresStaleRenderNeverAttachesAndDoesNotQueueExport(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := thumbnailDB(t)
	actor := Actor{UserID: owner, ActorID: owner, Kind: "human", Name: "tester"}
	started := make(chan struct{})
	release := make(chan struct{})
	svc := NewService(dbc, blockedThumbnailRenderer{started: started, release: release}, testThumbnailAssets{dbc: dbc})
	spec := json.RawMessage(`{"size":[1280,720],"layout":"split","quality":90,"layers":[]}`)
	thumb, err := svc.Create(ctx, actor, project, CreateInput{Name: "render race", Size: "yt", Layout: "split", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	var jobsBefore int64
	if err = dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs`).Scan(&jobsBefore); err != nil {
		t.Fatal(err)
	}
	type result struct {
		thumb    Thumbnail
		artifact RenderArtifact
		err      error
	}
	done := make(chan result, 1)
	go func() {
		rev := thumb.Rev
		t, a, e := svc.Render(ctx, actor, thumb.ID, &rev, false)
		done <- result{t, a, e}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("renderer did not start")
	}
	rev := thumb.Rev
	if _, err = svc.Mutate(ctx, actor, thumb.ID, &rev, "edit", "race with render", func(s map[string]any) error { s["quality"] = 80; return nil }); err != nil {
		t.Fatal(err)
	}
	close(release)
	r := <-done
	if !errors.Is(r.err, ErrConflict) {
		t.Fatalf("stale render result error=%v", r.err)
	}
	current, err := svc.Get(ctx, actor, thumb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Status != "draft" || current.AssetID.Valid {
		t.Fatalf("stale render attached: %+v", current)
	}
	renders, err := dbc.Queries(ctx).ListThumbnailRenders(ctx, thumb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(renders) != 0 {
		t.Fatalf("stale render association count=%d", len(renders))
	}
	var jobsAfter int64
	if err = dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs`).Scan(&jobsAfter); err != nil {
		t.Fatal(err)
	}
	if jobsAfter != jobsBefore {
		t.Fatalf("thumbnail render changed stitch export jobs: %d -> %d", jobsBefore, jobsAfter)
	}
}

type instantThumbnailRenderer struct{}

func (instantThumbnailRenderer) Render(context.Context, pgtype.UUID, json.RawMessage, bool) (RenderArtifact, error) {
	return RenderArtifact{JPEG: []byte{0xff, 0xd8, 0xff, 0xd9}, Width: 1280, Height: 720, Quality: 85}, nil
}

func TestPostgresRenderHistorySurvivesEditAndEditorCanReadAsset(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := thumbnailDB(t)
	actor := Actor{UserID: owner, ActorID: owner, Kind: "human", Name: "owner"}
	svc := NewService(dbc, instantThumbnailRenderer{}, testThumbnailAssets{dbc: dbc})
	raw := json.RawMessage(`{"size":[1280,720],"layout":"split","quality":90,"layers":[]}`)
	thumb, err := svc.Create(ctx, actor, project, CreateInput{Name: "history assets", Size: "yt", Layout: "split", Spec: raw})
	if err != nil {
		t.Fatal(err)
	}
	rev := thumb.Rev
	rendered, _, err := svc.Render(ctx, actor, thumb.ID, &rev, false)
	if err != nil {
		t.Fatal(err)
	}
	assetID := rendered.AssetID
	if !assetID.Valid {
		t.Fatal("rendered row has no asset")
	}
	rev = rendered.Rev
	if _, err = svc.Mutate(ctx, actor, thumb.ID, &rev, "edit", "second revision", func(s map[string]any) error { s["quality"] = 80; return nil }); err != nil {
		t.Fatal(err)
	}
	history, err := svc.RenderHistory(ctx, actor, thumb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].AssetID != assetID || history[0].Revision != 1 {
		t.Fatalf("render history=%+v", history)
	}
	editorID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, editorID, editorID.String(), editorID.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, `INSERT INTO stitch_project_grants(project_id,user_id,role) VALUES($1,$2,'editor')`, project, editorID); err != nil {
		t.Fatal(err)
	}
	asset, err := stitch.NewStore(dbc).GetAsset(ctx, editorID, project, assetID)
	if err != nil {
		t.Fatalf("editor could not read immutable render asset: %v", err)
	}
	if asset.ID != assetID {
		t.Fatalf("asset=%+v", asset)
	}
}
