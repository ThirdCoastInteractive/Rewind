package vision

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// faceReconciliationApplyConflictSQL is the production overlap check. The
// sqlc query keeps the same statement under another name.
const faceReconciliationApplyConflictSQL = `
SELECT EXISTS(
 SELECT 1
 FROM face_observations source
 JOIN face_index_sets source_set ON source_set.id=source.set_id
 JOIN videos source_video ON source_video.id=source_set.video_id
 JOIN face_observations target ON target.person_id=$2
 JOIN face_index_sets target_set ON target_set.id=target.set_id
 JOIN videos target_video ON target_video.id=target_set.video_id
 WHERE source.person_id=$1 AND source.assignment='automatic' AND source.eligible AND NOT source.dismissed
 AND source_set.video_id=$3 AND source_set.model_id=$4 AND source_set.active AND source_set.status='succeeded'
 AND target.eligible AND NOT target.dismissed
 AND target_set.video_id=$3 AND target_set.model_id=$4 AND target_set.active AND target_set.status='succeeded'
 AND source_video.deleted_at IS NULL AND target_video.deleted_at IS NULL
 AND COALESCE(source_video.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$5
 AND COALESCE(target_video.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$5
 AND abs(source.sample_ts-target.sample_ts)<=0.2
 AND face_box_iou(source.box,target.box)<0.1
)
`

// These tests exercise the production candidate SQL against an isolated pgvector
// fixture. They never write to the application tables in the integration DB.
func TestFaceReconciliationCandidatesIntegration(t *testing.T) {
	dsn := os.Getenv("FACE_RECONCILIATION_TEST_DSN")
	if dsn == "" {
		t.Skip("set FACE_RECONCILIATION_TEST_DSN to a disposable pgvector database")
	}

	tests := []struct {
		name                    string
		seed                    func(*testing.T, *faceReconciliationFixture) (string, string)
		wantCount               int
		wantEligible            bool
		checkIdentity           bool
		wantPopulation          int
		wantObservationOverflow bool
	}{
		{name: "positive match", seed: seedPositive, wantCount: 1, wantEligible: true, checkIdentity: true},
		{name: "manual source is protected", seed: seedManualSource, wantCount: 0},
		{name: "face correction protects source", seed: seedFaceCorrection, wantCount: 0},
		{name: "named source is protected", seed: seedNamedSource, wantCount: 0},
		{name: "foreign model is isolated", seed: seedForeignModel, wantCount: 0},
		{name: "foreign tenant is isolated", seed: seedForeignTenant, wantCount: 0},
		{name: "ambiguous competitors fail closed", seed: seedAmbiguous, wantCount: 1, checkIdentity: true},
		{name: "more than sixteen targets fail closed", seed: seedManyTargets, wantCount: 1, wantPopulation: 17},
		{name: "more than one hundred manual anchors fail closed", seed: seedManyAnchors, wantCount: 1, checkIdentity: true, wantObservationOverflow: true},
		{name: "cooccurring distinct boxes fail closed", seed: seedCooccurring, wantCount: 1, checkIdentity: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFaceReconciliationFixture(t, dsn)
			sourceID, targetID := tt.seed(t, f)
			got := f.proposals(t)
			if len(got) != tt.wantCount {
				t.Fatalf("got %d proposals, want %d: %+v", len(got), tt.wantCount, got)
			}
			if tt.wantCount == 0 {
				return
			}
			p := got[0]
			if tt.checkIdentity && (p.SourcePersonID != sourceID || p.TargetPersonID != targetID) {
				t.Fatalf("proposal identities = %s -> %s, want %s -> %s", p.SourcePersonID, p.TargetPersonID, sourceID, targetID)
			}
			if p.Eligible != tt.wantEligible {
				t.Fatalf("eligible = %v, want %v (proposal: %+v)", p.Eligible, tt.wantEligible, p)
			}
			if tt.wantPopulation != 0 && p.TargetPopulation != tt.wantPopulation {
				t.Fatalf("target population = %d, want %d (proposal: %+v)", p.TargetPopulation, tt.wantPopulation, p)
			}
			if tt.wantObservationOverflow && !p.TargetObservationOverflow {
				t.Fatalf("expected target observation overflow (proposal: %+v)", p)
			}
		})
	}
}

func TestFaceReconciliationApplyConflictIntegration(t *testing.T) {
	dsn := os.Getenv("FACE_RECONCILIATION_TEST_DSN")
	if dsn == "" {
		t.Skip("set FACE_RECONCILIATION_TEST_DSN to a disposable pgvector database")
	}
	f := newFaceReconciliationFixture(t, dsn)
	source, target := seedPositive(t, f)
	proposals := f.proposals(t)
	if len(proposals) != 1 || !proposals[0].Eligible {
		t.Fatalf("expected an initially eligible proposal, got %+v", proposals)
	}
	var conflicts bool
	err := f.tx.QueryRow(context.Background(), faceReconciliationApplyConflictSQL, source, target, f.videoID, f.model, f.tenantID).Scan(&conflicts)
	if err != nil {
		t.Fatalf("check initial apply conflict: %v", err)
	}
	if conflicts {
		t.Fatal("unexpected initial apply conflict")
	}
	// Model a competing assignment arriving after proposal generation. Even an
	// automatic target observation with a distinct box must block the apply.
	if _, err = f.tx.Exec(context.Background(), `UPDATE face_observations SET sample_ts=5,assignment='automatic' WHERE person_id=$1`, target); err != nil {
		t.Fatalf("add competing automatic target observation: %v", err)
	}
	if err = f.tx.QueryRow(context.Background(), faceReconciliationApplyConflictSQL, source, target, f.videoID, f.model, f.tenantID).Scan(&conflicts); err != nil {
		t.Fatalf("check apply conflict after competing observation: %v", err)
	}
	if !conflicts {
		t.Fatal("expected concurrent cooccurrence to block apply")
	}
}

type faceReconciliationFixture struct {
	tx                pgx.Tx
	tenantID, videoID string
	model             string
	setID             string
}

func newFaceReconciliationFixture(t *testing.T, dsn string) *faceReconciliationFixture {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect disposable reconciliation DB: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin fixture transaction: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	ddl := `
CREATE TEMP TABLE videos(id uuid PRIMARY KEY, tenant_id uuid, deleted_at timestamptz);
CREATE TEMP TABLE face_index_sets(id uuid PRIMARY KEY, video_id uuid, model_id text, active bool, status text, asset_fingerprint text);
CREATE TEMP TABLE people(id uuid PRIMARY KEY, merged_into uuid, name text, creator_id uuid, hidden bool);
CREATE TEMP TABLE face_observations(id uuid PRIMARY KEY, set_id uuid, person_id uuid, assignment text, sample_ts float8, box jsonb, embedding vector(512), eligible bool, dismissed bool);
CREATE TEMP TABLE face_corrections(video_id uuid, asset_fingerprint text, sample_ts float8, box jsonb);
CREATE FUNCTION pg_temp.face_box_iou(a jsonb,b jsonb) RETURNS float8 LANGUAGE sql IMMUTABLE AS $$
 WITH q AS (SELECT (a->>'x1')::float8 ax1,(a->>'y1')::float8 ay1,(a->>'x2')::float8 ax2,(a->>'y2')::float8 ay2,
 (b->>'x1')::float8 bx1,(b->>'y1')::float8 by1,(b->>'x2')::float8 bx2,(b->>'y2')::float8 by2),
 areas AS (SELECT greatest(0,least(ax2,bx2)-greatest(ax1,bx1))*greatest(0,least(ay2,by2)-greatest(ay1,by1)) overlap,
 (ax2-ax1)*(ay2-ay1)+(bx2-bx1)*(by2-by1) combined FROM q)
 SELECT coalesce(overlap/nullif(combined-overlap,0),0) FROM areas $$;`
	if _, err = tx.Exec(ctx, ddl); err != nil {
		t.Fatalf("create temporary fixture tables (requires pgvector and face schema support): %v", err)
	}
	if _, err = tx.Exec(ctx, `SET LOCAL search_path=pg_temp,public; SET LOCAL statement_timeout='8s'`); err != nil {
		t.Fatalf("configure fixture transaction: %v", err)
	}
	f := &faceReconciliationFixture{tx: tx, tenantID: uuid.NewString(), videoID: uuid.NewString(), model: "test-face-model", setID: uuid.NewString()}
	if _, err = tx.Exec(ctx, `INSERT INTO videos(id,tenant_id) VALUES($1,$2)`, f.videoID, f.tenantID); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO face_index_sets(id,video_id,model_id,active,status,asset_fingerprint) VALUES($1,$2,$3,true,'succeeded','fixture')`, f.setID, f.videoID, f.model); err != nil {
		t.Fatalf("seed video/index set: %v", err)
	}
	return f
}

func (f *faceReconciliationFixture) person(t *testing.T, name string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := f.tx.Exec(context.Background(), `INSERT INTO people(id,name,hidden) VALUES($1,$2,false)`, id, name); err != nil {
		t.Fatalf("insert person: %v", err)
	}
	return id
}

func (f *faceReconciliationFixture) observation(t *testing.T, person, assignment string, sampleTS float64, angle float64, box string) {
	t.Helper()
	if box == "" {
		box = `{"x1":0,"y1":0,"x2":10,"y2":10}`
	}
	vec := fmt.Sprintf("[%s,%s%s]", strconv.FormatFloat(math.Cos(angle), 'f', 8, 64), strconv.FormatFloat(math.Sin(angle), 'f', 8, 64), strings.Repeat(",0", 510))
	_, err := f.tx.Exec(context.Background(), `INSERT INTO face_observations(id,set_id,person_id,assignment,sample_ts,box,embedding,eligible,dismissed)
VALUES($1,$2,$3,$4,$5,$6::jsonb,$7::vector,true,false)`, uuid.NewString(), f.setID, person, assignment, sampleTS, box, vec)
	if err != nil {
		t.Fatalf("insert observation: %v", err)
	}
}

func (f *faceReconciliationFixture) source(t *testing.T, manual bool) string {
	t.Helper()
	id := f.person(t, "")
	for _, ts := range []float64{5, 10, 35, 40, 65} {
		f.observation(t, id, "automatic", ts, 0, "")
	}
	if manual {
		f.observation(t, id, "manual", 90, 0, "")
	}
	return id
}

func (f *faceReconciliationFixture) target(t *testing.T, times []float64, angle float64) string {
	t.Helper()
	id := f.person(t, "Known person")
	for _, ts := range times {
		f.observation(t, id, "manual", ts, angle, `{"x1":100,"y1":0,"x2":110,"y2":10}`)
	}
	return id
}

func seedPositive(t *testing.T, f *faceReconciliationFixture) (string, string) {
	source := f.source(t, false)
	target := f.target(t, []float64{200, 230, 260}, 0)
	return source, target
}

func seedManualSource(t *testing.T, f *faceReconciliationFixture) (string, string) {
	source := f.source(t, true)
	target := f.target(t, []float64{200, 230, 260}, 0)
	return source, target
}

func seedFaceCorrection(t *testing.T, f *faceReconciliationFixture) (string, string) {
	source, target := seedPositive(t, f)
	_, err := f.tx.Exec(context.Background(), `INSERT INTO face_corrections(video_id,asset_fingerprint,sample_ts,box) VALUES($1,'fixture',5,'{"x1":0,"y1":0,"x2":10,"y2":10}'::jsonb)`, f.videoID)
	if err != nil {
		t.Fatalf("insert face correction: %v", err)
	}
	return source, target
}

func seedNamedSource(t *testing.T, f *faceReconciliationFixture) (string, string) {
	source, target := seedPositive(t, f)
	if _, err := f.tx.Exec(context.Background(), `UPDATE people SET name='Reviewed person' WHERE id=$1`, source); err != nil {
		t.Fatalf("name source person: %v", err)
	}
	return source, target
}

func seedForeignModel(t *testing.T, f *faceReconciliationFixture) (string, string) {
	_, _ = seedPositive(t, f)
	if _, err := f.tx.Exec(context.Background(), `UPDATE face_index_sets SET model_id='different-model'`); err != nil {
		t.Fatalf("set foreign model: %v", err)
	}
	return "", ""
}

func seedForeignTenant(t *testing.T, f *faceReconciliationFixture) (string, string) {
	_, _ = seedPositive(t, f)
	if _, err := f.tx.Exec(context.Background(), `UPDATE videos SET tenant_id=$1`, uuid.NewString()); err != nil {
		t.Fatalf("set foreign tenant: %v", err)
	}
	return "", ""
}

func seedAmbiguous(t *testing.T, f *faceReconciliationFixture) (string, string) {
	source, target := seedPositive(t, f)
	f.target(t, []float64{210, 240, 270}, .2)
	return source, target
}

func seedManyTargets(t *testing.T, f *faceReconciliationFixture) (string, string) {
	source := f.source(t, false)
	var first string
	for i := 0; i < 17; i++ {
		angle := .5 + float64(i)*.02
		if i == 0 {
			angle = 0
		}
		id := f.target(t, []float64{200, 230, 260}, angle)
		if i == 0 {
			first = "00000000-0000-0000-0000-000000000001"
			if _, err := f.tx.Exec(context.Background(), `UPDATE face_observations SET person_id=$2 WHERE person_id=$1`, id, first); err != nil {
				t.Fatalf("move best target observations to first UUID: %v", err)
			}
			if _, err := f.tx.Exec(context.Background(), `UPDATE people SET id=$2 WHERE id=$1`, id, first); err != nil {
				t.Fatalf("move best target to first UUID: %v", err)
			}
		}
	}
	return source, first
}

func seedManyAnchors(t *testing.T, f *faceReconciliationFixture) (string, string) {
	source := f.source(t, false)
	times := make([]float64, 101)
	for i := range times {
		times[i] = 200 + float64(i*30)
	}
	target := f.target(t, times, 0)
	return source, target
}

func seedCooccurring(t *testing.T, f *faceReconciliationFixture) (string, string) {
	source := f.source(t, false)
	target := f.target(t, []float64{200, 230, 260}, 0)
	f.observation(t, target, "automatic", 5, 0, `{"x1":100,"y1":0,"x2":110,"y2":10}`)
	return source, target
}

func (f *faceReconciliationFixture) proposals(t *testing.T) []FaceReconciliationProposal {
	t.Helper()
	rows, err := f.tx.Query(context.Background(), faceReconciliationCandidatesSQL, f.tenantID, f.model, f.videoID)
	if err != nil {
		t.Fatalf("run face reconciliation candidate SQL: %v", err)
	}
	defer rows.Close()
	var out []FaceReconciliationProposal
	for rows.Next() {
		var p FaceReconciliationProposal
		if err := rows.Scan(&p.SourcePersonID, &p.TargetPersonID, &p.SourceFaces, &p.SourceSupported, &p.SourceBins, &p.TargetAnchors, &p.TargetSupported, &p.TargetBins, &p.MeanDistance, &p.NextTargetDistance, &p.HasCooccurrence, &p.TargetPopulation, &p.TargetObservationOverflow); err != nil {
			t.Fatalf("scan candidate: %v", err)
		}
		p.Eligible = faceReconciliationEligible(p)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read candidates: %v", err)
	}
	return out
}
