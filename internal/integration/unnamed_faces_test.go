//go:build integration

package integration

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/vision"
)

func TestUnnamedFaceReconciliation(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES('unnamed-test','antelopev2','r1','recipe',512,'test'),('other-unnamed-test','buffalo_l','r1','recipe',512,'test')`); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"duplicates", "three duplicates", "chain", "manual", "named", "correction", "cooccurrence", "outlier", "foreign model", "foreign tenant",
		"at limit", "over limit", "ineligible", "single bin", "historical manual", "historical correction", "other active model", "too many people"} {
		t.Run(scenario, func(t *testing.T) {
			video, _ := faceTestVideo(t, dbc)
			var set uuid.UUID
			if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active) VALUES($1,'unnamed-test','asset',5,0,500,'succeeded',true) RETURNING id`, video).Scan(&set); err != nil {
				t.Fatal(err)
			}
			groups := 2
			if scenario == "three duplicates" || scenario == "chain" {
				groups = 3
			}
			ids := make([]uuid.UUID, groups)
			for g := 0; g < groups; g++ {
				ids[g] = uuid.New()
				if _, err := dbc.Pool.Exec(ctx, `INSERT INTO people(id,name) VALUES($1,'')`, ids[g]); err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 5; i++ {
					at := float64(g*200 + i*30)
					box := `{"x1":0,"y1":0,"x2":40,"y2":40}`
					angle := float64(g) * 0.04
					if scenario == "chain" {
						angle = float64(g) * 0.5
					}
					assignment := "automatic"
					if scenario == "manual" && g == 0 && i == 0 {
						assignment = "manual"
					}
					if scenario == "cooccurrence" && g == 1 {
						at = float64(i * 30)
						box = `{"x1":60,"y1":0,"x2":100,"y2":40}`
					}
					if scenario == "outlier" && g == 1 && i == 0 {
						angle = 1.4
					}
					vector := fmt.Sprintf("[%g,%g%s]", math.Cos(angle), math.Sin(angle), strings.Repeat(",0", 510))
					if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment) VALUES($1,$2,$3,$4,'fixture',100,100,$5,0.9,true,$6::vector,$7,$8)`, set, g*5+i, g, at, box, vector, ids[g], assignment); err != nil {
						t.Fatal(err)
					}
				}
			}
			switch scenario {
			case "at limit", "over limit":
				// The first five observations are already present. The extra
				// observation in the second case must veto the whole group.
				last := 2000
				if scenario == "over limit" {
					last++
				}
				if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment)
                    SELECT set_id,i,0,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment
                    FROM face_observations CROSS JOIN generate_series(6,$2::int) i WHERE set_id=$1 AND sample_index=0`, set, last); err != nil {
					t.Fatal(err)
				}
			case "ineligible":
				if _, err := dbc.Pool.Exec(ctx, "UPDATE face_observations SET eligible=false WHERE set_id=$1 AND sample_index=0", set); err != nil {
					t.Fatal(err)
				}
			case "single bin":
				if _, err := dbc.Pool.Exec(ctx, "UPDATE face_observations SET sample_ts=sample_index WHERE person_id=$1", ids[0]); err != nil {
					t.Fatal(err)
				}
			case "too many people":
				if _, err := dbc.Pool.Exec(ctx, `WITH extra AS (INSERT INTO people(name) SELECT '' FROM generate_series(1,127) RETURNING id)
                    INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment)
                    SELECT f.set_id,10+row_number() OVER (),0,f.sample_ts,f.frame_ref,f.width,f.height,f.box,f.score,true,f.embedding,extra.id,'automatic'
                    FROM face_observations f CROSS JOIN extra WHERE f.set_id=$1 AND sample_index=0`, set); err != nil {
					t.Fatal(err)
				}
			case "historical manual", "historical correction", "other active model":
				// Keep the matching local groups intact. Evidence on a
				// different set can still make an automatic merge unsafe.
				if _, err := dbc.Pool.Exec(ctx, `WITH other AS (
                    INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active)
                    VALUES($1,'other-unnamed-test','other',5,0,500,'succeeded',$3) RETURNING id)
                    INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment)
                    SELECT other.id,0,0,f.sample_ts,f.frame_ref,f.width,f.height,f.box,f.score,true,f.embedding,f.person_id,
                        CASE WHEN $4::boolean THEN 'manual' ELSE 'automatic' END
                    FROM face_observations f CROSS JOIN other WHERE f.set_id=$2 AND sample_index=0`, video, set, scenario == "other active model", scenario == "historical manual"); err != nil {
					t.Fatal(err)
				}
				if scenario == "historical correction" {
					if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_corrections(video_id,asset_fingerprint,sample_ts,box,person_id,dismissed)
                        SELECT $1,'other',sample_ts,box,NULL,true FROM face_observations WHERE set_id=$2 AND sample_index=0`, video, set); err != nil {
						t.Fatal(err)
					}
				}
			case "named":
				if _, err := dbc.Pool.Exec(ctx, `UPDATE people SET name='Reviewed' WHERE id=$1`, ids[0]); err != nil {
					t.Fatal(err)
				}
			case "correction":
				if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_corrections(video_id,asset_fingerprint,sample_ts,box,person_id,dismissed) VALUES($1,'asset',0,'{"x1":0,"y1":0,"x2":40,"y2":40}',NULL,true)`, video); err != nil {
					t.Fatal(err)
				}
			case "foreign model":
				if _, err := dbc.Pool.Exec(ctx, `UPDATE face_index_sets SET model_id='other-unnamed-test' WHERE id=$1`, set); err != nil {
					t.Fatal(err)
				}
			case "foreign tenant":
				if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET tenant_id=$2 WHERE id=$1`, video, uuid.New()); err != nil {
					t.Fatal(err)
				}
			}
			tenant := pgtype.UUID{Valid: true}
			want := 0
			if scenario == "duplicates" || scenario == "three duplicates" || scenario == "at limit" {
				want = groups - 1
			}
			if scenario == "chain" {
				want = 1
			}
			preview, err := vision.ReconcileUnnamedFaces(ctx, dbc, "unnamed-test", tenant, video, false)
			if err != nil {
				t.Fatal(err)
			}
			if (preview > 0) != (want > 0) {
				t.Fatalf("preview=%d want matches=%d", preview, want)
			}
			// Exercise the same safety checks with precomputed centers. The
			// uncached preview above must agree with the one used for apply.
			if _, err = dbc.Queries(ctx).RefreshFaceGroupCenters(ctx, 512); err != nil {
				t.Fatal(err)
			}
			cached, err := vision.ReconcileUnnamedFaces(ctx, dbc, "unnamed-test", tenant, video, false)
			if err != nil || cached != preview {
				t.Fatalf("cached preview=%d, live=%d: %v", cached, preview, err)
			}
			var count int
			if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM people WHERE id=ANY($1::uuid[]) AND merged_into IS NOT NULL`, ids).Scan(&count); err != nil || count != 0 {
				t.Fatalf("preview changed identities: %d %v", count, err)
			}
			got, err := vision.ReconcileUnnamedFaces(ctx, dbc, "unnamed-test", tenant, video, true)
			if err != nil || got != want {
				t.Fatalf("merged=%d want=%d err=%v", got, want, err)
			}
			if want > 0 {
				if err := dbc.Pool.QueryRow(ctx, `SELECT count(DISTINCT person_id) FROM face_observations WHERE set_id=$1 AND assignment='automatic'`, set).Scan(&count); err != nil || count != groups-want {
					t.Fatalf("automatic provenance/group count: %d %v", count, err)
				}
				again, err := vision.ReconcileUnnamedFaces(ctx, dbc, "unnamed-test", tenant, video, true)
				if err != nil || again != 0 {
					t.Fatalf("not idempotent: %d %v", again, err)
				}
			}
		})
	}
}

func TestNamedFacesSurviveModelReplacement(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	video, _ := faceTestVideo(t, dbc)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES('old-named','buffalo_l','r1','r',512,'test'),('new-named','antelopev2','r1','r',512,'test')`); err != nil {
		t.Fatal(err)
	}
	var oldSet, newSet, person uuid.UUID
	for _, item := range []struct {
		model string
		id    *uuid.UUID
	}{{"old-named", &oldSet}, {"new-named", &newSet}} {
		if err := dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active) VALUES($1,$2,'same-media',5,0,90,'succeeded',true) RETURNING id`, video, item.model).Scan(item.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := dbc.Pool.QueryRow(ctx, `INSERT INTO people(name) VALUES('Named by user') RETURNING id`).Scan(&person); err != nil {
		t.Fatal(err)
	}
	box := `{"x1":0,"y1":0,"x2":40,"y2":40}`
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment) VALUES($1,0,0,5,'old',100,100,$2,0.9,true,$3::vector,$4,'automatic')`, oldSet, box, testFaceVector(1, 0), person); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding) VALUES($1,0,0,5,'new',100,100,$2,0.9,true,$3::vector)`, newSet, box, testFaceVector(0, 1)); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx)
	if err := q.RestoreNamedFaceAssignments(ctx, pgtype.UUID{Bytes: newSet, Valid: true}); err != nil {
		t.Fatal(err)
	}
	var got uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `SELECT person_id FROM face_observations WHERE set_id=$1`, newSet).Scan(&got); err != nil || got != person {
		t.Fatalf("name lost across orthogonal model spaces: %s %v", got, err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO face_corrections(video_id,asset_fingerprint,sample_ts,box,dismissed) VALUES($1,'same-media',5,$2,true)`, video, box); err != nil {
		t.Fatal(err)
	}
	if err := q.RestoreFaceCorrections(ctx, pgtype.UUID{Bytes: newSet, Valid: true}); err != nil {
		t.Fatal(err)
	}
	var dismissed bool
	if err := dbc.Pool.QueryRow(ctx, `SELECT dismissed AND person_id IS NULL AND assignment='manual' FROM face_observations WHERE set_id=$1`, newSet).Scan(&dismissed); err != nil || !dismissed {
		t.Fatalf("manual correction did not win: %v %v", dismissed, err)
	}
}

func TestUnnamedFaceCenterInvalidation(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	video, _ := faceTestVideo(t, dbc)
	q := dbc.Queries(ctx)
	tenant := pgtype.UUID{Valid: true}
	a, b := uuid.New(), uuid.New()
	active, retired := uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES('center','center','1','r',512,'test')")
	exec("INSERT INTO people(id,name) VALUES($1,''),($2,'')", a, b)
	exec(`INSERT INTO face_index_sets(id,video_id,model_id,asset_fingerprint,end_ts,status,active)
        VALUES ($1,$3,'center','active',500,'succeeded',true),($2,$3,'center','retired',500,'succeeded',false)`, active, retired, video)
	vector := func(first, second int) string {
		return fmt.Sprintf("[%d,%d%s]", first, second, strings.Repeat(",0", 510))
	}
	insert := func(set, person uuid.UUID, offset int, embedding string) {
		t.Helper()
		exec(`INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding,person_id,assignment)
        SELECT $1,i,0,i*31,'test',100,100,'{"x1":0,"y1":0,"x2":40,"y2":40}',0.9,true,$2::vector,$3,'automatic'
        FROM generate_series($4::int,$4::int+2) i`, set, embedding, person, offset)
	}
	check := func(want int) {
		t.Helper()
		n, err := vision.ReconcileUnnamedFaces(ctx, dbc, "center", tenant, video, false)
		if err != nil || n != want {
			t.Fatalf("preview %d want %d: %v", n, want, err)
		}
	}
	refresh := func(want int32) {
		t.Helper()
		if n, err := q.RefreshFaceGroupCenters(ctx, 32); err != nil || n != want {
			t.Fatalf("refreshed %d want %d: %v", n, want, err)
		}
	}
	insert(active, a, 0, vector(1, 0))
	insert(active, b, 4, vector(1, 0))
	refresh(2)
	refresh(0)
	check(1)
	insert(retired, a, 8, vector(0, 1))
	refresh(1)
	check(1) // The average including retired observations would reject this pair.
	exec("UPDATE face_index_sets SET active=true WHERE id=$1", retired)
	check(0)
	exec("DELETE FROM face_observations WHERE set_id=$1", retired)
	refresh(1)
	check(1)
	exec("UPDATE face_observations SET embedding=$1::vector WHERE person_id=$2", vector(0, 1), b)
	check(0)
	// A concurrent reassignment must not let the stale snapshot get
	// published, or hold up a maintenance sweep behind the editing session.
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "UPDATE face_observations SET person_id=$1 WHERE person_id=$2 AND sample_index=4", a, b); err != nil {
		t.Fatal(err)
	}
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if n, err := q.RefreshFaceGroupCenters(bounded, 32); err != nil || n != 0 {
		t.Fatalf("refresh raced with assignment: updated %d: %v", n, err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	refresh(1)
	check(0)
	exec("UPDATE face_observations SET person_id=$1 WHERE person_id=$2 AND sample_index=4", a, b)
	refresh(2)
	check(0)
}
