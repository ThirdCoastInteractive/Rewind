//go:build integration

package people

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
)

func batchMergeIntegrationStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	const dsn = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil { t.Fatal(err) }
	schema := "person_merge_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil { t.Fatal(err) }
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil { admin.Close(); t.Fatal(err) }
	admin.Close()
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	dbc := &db.DatabaseConnection{Pool: pool}
	goose.SetTableName(schema + ".goose_db_version")
	if err := dbc.Migrate(ctx); err != nil { goose.SetTableName("goose_db_version"); t.Fatal(err) }
	goose.SetTableName("goose_db_version")
	t.Cleanup(func(){ admin, e := pgxpool.NewWithConfig(context.Background(), cfg); if e == nil { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); admin.Close() } })
	return NewStore(dbc), ctx
}

func insertMergeTestPerson(t *testing.T, store *Store, ctx context.Context, name string) string {
	t.Helper()
	id := uuid.New()
	if _, err := store.db.Pool.Exec(ctx, `INSERT INTO people(id,name) VALUES($1,$2)`, id, name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = store.db.Pool.Exec(context.Background(), `DELETE FROM people WHERE id=$1`, id) })
	return id.String()
}

func mergeTestUUIDs(ids ...string) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		out = append(out, uuid.MustParse(id))
	}
	return out
}

func TestMergePeopleBatchDryRunAndApply(t *testing.T) {
	store, ctx := batchMergeIntegrationStore(t)
	keeper := insertMergeTestPerson(t, store, ctx, "Batch keeper "+uuid.NewString())
	sourceA := insertMergeTestPerson(t, store, ctx, "Batch source A "+uuid.NewString())
	sourceB := insertMergeTestPerson(t, store, ctx, "Batch source B "+uuid.NewString())
	for _, item := range []struct{ id, alias string }{{sourceA, "source alias A"}, {sourceB, "source alias B"}} {
		if _, err := store.db.Pool.Exec(ctx, `INSERT INTO person_aliases(person_id,alias) VALUES($1,$2)`, item.id, item.alias); err != nil {
			t.Fatal(err)
		}
	}
	preview, err := store.MergePeopleBatch(ctx, []string{sourceB, sourceA}, keeper, true)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.DryRun || preview.AliasCount != 2 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	var merged int
	if err := store.db.Pool.QueryRow(ctx, `SELECT count(*) FROM people WHERE id=ANY($1::uuid[]) AND merged_into IS NOT NULL`, mergeTestUUIDs(sourceA, sourceB)).Scan(&merged); err != nil {
		t.Fatal(err)
	}
	if merged != 0 {
		t.Fatal("preview changed source redirects")
	}
	if _, err := store.MergePeopleBatch(ctx, []string{sourceB, sourceA}, keeper, false); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Pool.QueryRow(ctx, `SELECT count(*) FROM people WHERE id=ANY($1::uuid[]) AND merged_into=$2`, mergeTestUUIDs(sourceA, sourceB), uuid.MustParse(keeper)).Scan(&merged); err != nil {
		t.Fatal(err)
	}
	if merged != 2 {
		t.Fatalf("merged redirects=%d, want 2", merged)
	}
	var aliases int
	if err := store.db.Pool.QueryRow(ctx, `SELECT count(*) FROM person_aliases WHERE person_id=$1 AND alias IN ('source alias A','source alias B')`, keeper).Scan(&aliases); err != nil {
		t.Fatal(err)
	}
	if aliases != 2 {
		t.Fatalf("keeper aliases=%d, want 2", aliases)
	}
}

func TestMergePeopleBatchApplyRollsBackEverySourceOnFailure(t *testing.T) {
	store, ctx := batchMergeIntegrationStore(t)
	keeper := insertMergeTestPerson(t, store, ctx, "Rollback keeper "+uuid.NewString())
	sourceA := insertMergeTestPerson(t, store, ctx, "Rollback source A "+uuid.NewString())
	sourceB := insertMergeTestPerson(t, store, ctx, "Rollback source B "+uuid.NewString())
	if _, err := store.db.Pool.Exec(ctx, `INSERT INTO person_aliases(person_id,alias) VALUES($1,'must roll back')`, sourceA); err != nil {
		t.Fatal(err)
	}
	schema := "merge_fail_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	trigger := "fail_selected_person_merge"
	function := "raise_on_selected_merge"
	if _, err := store.db.Pool.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	_, err := store.db.Pool.Exec(ctx, fmt.Sprintf(`CREATE FUNCTION %s.%s() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.id = '%s'::uuid AND NEW.merged_into IS NOT NULL THEN RAISE EXCEPTION 'forced merge failure'; END IF; RETURN NEW; END $$`, schema, function, sourceB))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Pool.Exec(ctx, fmt.Sprintf(`CREATE TRIGGER %s BEFORE UPDATE OF merged_into ON people FOR EACH ROW EXECUTE FUNCTION %s.%s()`, trigger, schema, function)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = store.db.Pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+trigger+` ON people`)
		_, _ = store.db.Pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`)
	})
	if _, err := store.MergePeopleBatch(ctx, []string{sourceA, sourceB}, keeper, false); err == nil {
		t.Fatal("expected forced merge failure")
	}
	var merged int
	if err := store.db.Pool.QueryRow(ctx, `SELECT count(*) FROM people WHERE id=ANY($1::uuid[]) AND merged_into IS NOT NULL`, mergeTestUUIDs(sourceA, sourceB)).Scan(&merged); err != nil {
		t.Fatal(err)
	}
	if merged != 0 {
		t.Fatalf("partial redirects remained after failure: %d", merged)
	}
	var aliasOwner string
	if err := store.db.Pool.QueryRow(ctx, `SELECT person_id::text FROM person_aliases WHERE alias='must roll back'`).Scan(&aliasOwner); err != nil {
		t.Fatal(err)
	}
	if aliasOwner != sourceA {
		t.Fatalf("alias moved despite rollback: owner=%s", aliasOwner)
	}
}

func TestMergePeopleBatchRevalidatesAfterPreview(t *testing.T) {
	store, ctx := batchMergeIntegrationStore(t)
	keeper := insertMergeTestPerson(t, store, ctx, "Revalidation keeper "+uuid.NewString())
	sourceA := insertMergeTestPerson(t, store, ctx, "Revalidation source A "+uuid.NewString())
	sourceB := insertMergeTestPerson(t, store, ctx, "Revalidation source B "+uuid.NewString())
	if _, err := store.MergePeopleBatch(ctx, []string{sourceA, sourceB}, keeper, true); err != nil {
		t.Fatal(err)
	}
	other := insertMergeTestPerson(t, store, ctx, "Other keeper "+uuid.NewString())
	if _, err := store.db.Pool.Exec(ctx, `UPDATE people SET merged_into=$2 WHERE id=$1`, sourceB, other); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MergePeopleBatch(ctx, []string{sourceA, sourceB}, keeper, false); err == nil {
		t.Fatal("apply accepted a source that changed after preview")
	}
	var into string
	if err := store.db.Pool.QueryRow(ctx, `SELECT COALESCE(merged_into::text,'') FROM people WHERE id=$1`, uuid.MustParse(sourceA)).Scan(&into); err != nil {
		t.Fatal(err)
	}
	if into != "" {
		t.Fatalf("source A was merged before validating source B: %s", into)
	}
}

func TestMergePeopleBatchRejectsRenamedParticipantAfterPreview(t *testing.T) {
	store, ctx := batchMergeIntegrationStore(t)
	keeper := insertMergeTestPerson(t, store, ctx, "Snapshot keeper "+uuid.NewString())
	source := insertMergeTestPerson(t, store, ctx, "Snapshot source "+uuid.NewString())
	preview, err := store.MergePeopleBatchInTenant(ctx, []string{source}, keeper, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Pool.Exec(ctx, `UPDATE people SET name=name||' renamed',revision=revision+1 WHERE id=$1`, uuid.MustParse(source)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MergePeopleBatchConfirm(ctx, []string{source}, keeper, false, "", preview.Snapshots); !errors.Is(err, ErrPersonMergeChanged) {
		t.Fatalf("apply error=%v, want stale snapshot", err)
	}
	var merged bool
	if err := store.db.Pool.QueryRow(ctx, `SELECT merged_into IS NOT NULL FROM people WHERE id=$1`, uuid.MustParse(source)).Scan(&merged); err != nil {
		t.Fatal(err)
	}
	if merged {
		t.Fatal("renamed source was merged from a stale preview")
	}
}


func addMergeFace(t *testing.T, store *Store, ctx context.Context, person string, video uuid.UUID, sample int, fingerprint string) uuid.UUID {
 t.Helper()
 if _, err := store.db.Pool.Exec(ctx, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES($1,'batch test','1','test',512,'test') ON CONFLICT DO NOTHING`, "merge-test-"+fingerprint); err != nil { t.Fatal(err) }
 var set uuid.UUID
 if err := store.db.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,status,active,end_ts) VALUES($1,$2,$3,'succeeded',true,30) RETURNING id`, video,"merge-test-"+fingerprint,fingerprint).Scan(&set); err != nil { t.Fatal(err) }
 var obs uuid.UUID
 if err := store.db.Pool.QueryRow(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment) VALUES($1,$2,0,$3,'test',100,100,'{"x":1}'::jsonb,0.9,true,array_fill(0::real,ARRAY[512])::vector,$4,'automatic') RETURNING id`,set,sample,float64(sample),uuid.MustParse(person)).Scan(&obs); err != nil { t.Fatal(err) }
 return obs
}

func TestMergePeopleBatchPreservesAndAdoptsValidFacePortraits(t *testing.T) {
 store, ctx := batchMergeIntegrationStore(t)
 keeper := insertMergeTestPerson(t,store,ctx,"Face keeper "+uuid.NewString())
 source := insertMergeTestPerson(t,store,ctx,"Face source "+uuid.NewString())
 var video uuid.UUID
 if err := store.db.Pool.QueryRow(ctx,`INSERT INTO videos(src,archived_by,title) VALUES($1,'00000000-0000-0000-0000-000000000000','face test') RETURNING id`,"merge-face-"+uuid.NewString()).Scan(&video); err != nil { t.Fatal(err) }
 t.Cleanup(func(){ _,_ = store.db.Pool.Exec(context.Background(),`DELETE FROM videos WHERE id=$1`,video) })
 sourceFace:=addMergeFace(t,store,ctx,source,video,0,"source-face-"+uuid.NewString())
 if _,err:=store.db.Pool.Exec(ctx,`UPDATE people SET representative_id=$2 WHERE id=$1`,uuid.MustParse(source),sourceFace);err!=nil { t.Fatal(err) }
 preview,err:=store.MergePeopleBatchInTenant(ctx,[]string{source},keeper,true,"")
 if err!=nil { t.Fatal(err) }
 if preview.AffectedVideos!=1 { t.Fatalf("projected unique keeper videos=%d, want 1",preview.AffectedVideos) }
 if _,err:=store.MergePeopleBatch(ctx,[]string{source},keeper,false);err!=nil { t.Fatal(err) }
 var representative uuid.UUID
 if err:=store.db.Pool.QueryRow(ctx,`SELECT representative_id FROM people WHERE id=$1`,uuid.MustParse(keeper)).Scan(&representative);err!=nil { t.Fatal(err) }
 if representative!=sourceFace { t.Fatalf("adopted portrait=%s, want source %s",representative,sourceFace) }
 var correctionPerson uuid.UUID
 var assignment string
 if err:=store.db.Pool.QueryRow(ctx,`SELECT c.person_id,f.assignment FROM face_corrections c JOIN face_observations f ON f.person_id=c.person_id JOIN face_index_sets s ON s.id=f.set_id WHERE s.video_id=$1 LIMIT 1`,video).Scan(&correctionPerson,&assignment);err!=nil { t.Fatal(err) }
 if correctionPerson!=uuid.MustParse(keeper) || assignment!="manual" { t.Fatalf("reindex-safe correction person=%s assignment=%s",correctionPerson,assignment) }
}
