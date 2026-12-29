package vision

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// FaceReconciliationProposal reports the bounded evidence for one automatic cluster.
type FaceReconciliationProposal struct {
	SourcePersonID            string
	TargetPersonID            string
	SourceFaces               int
	SourceSupported           int
	SourceBins                int
	TargetAnchors             int
	TargetSupported           int
	TargetBins                int
	MeanDistance              float64
	NextTargetDistance        float64
	HasCooccurrence           bool
	TargetPopulation          int
	TargetObservationOverflow bool
	Eligible                  bool
}

// ReconcileAutomaticFaces proposes or applies bounded assignments within one video,
// model, and tenant. Applying preserves automatic provenance and manual corrections.
func ReconcileAutomaticFaces(ctx context.Context, dbc *db.DatabaseConnection, model string, tenant, video pgtype.UUID, apply bool) ([]FaceReconciliationProposal, error) {
	if _, err := ReconcileUnnamedFaces(ctx, dbc, model, tenant, video, apply); err != nil {
		return nil, err
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SET LOCAL statement_timeout = '8s'`); err != nil {
		return nil, err
	}
	if _, err = sqlcQueries(tx).FaceReconciliationReconcileAutomaticFaces(ctx); err != nil {
		return nil, err
	}
	rows, err := sqlcQueries(tx).FaceReconciliationCandidatesArgs(ctx, tenant, model, video)
	if err != nil {
		return nil, err
	}
	proposals := make([]FaceReconciliationProposal, 0)
	for _, sqlcRow := range rows {
		var p FaceReconciliationProposal
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&p.SourcePersonID, sqlcRow.BestSourceID); err != nil {
				return err
			}
			if err := sqlcAssign(&p.TargetPersonID, sqlcRow.BestTargetID); err != nil {
				return err
			}
			if err := sqlcAssign(&p.SourceFaces, sqlcRow.SourceFaces); err != nil {
				return err
			}
			if err := sqlcAssign(&p.SourceSupported, sqlcRow.SourceSupported); err != nil {
				return err
			}
			if err := sqlcAssign(&p.SourceBins, sqlcRow.SourceBins); err != nil {
				return err
			}
			if err := sqlcAssign(&p.TargetAnchors, sqlcRow.TargetAnchors); err != nil {
				return err
			}
			if err := sqlcAssign(&p.TargetSupported, sqlcRow.TargetSupported); err != nil {
				return err
			}
			if err := sqlcAssign(&p.TargetBins, sqlcRow.TargetBins); err != nil {
				return err
			}
			if err := sqlcAssign(&p.MeanDistance, sqlcRow.MeanDistance); err != nil {
				return err
			}
			if err := sqlcAssign(&p.NextTargetDistance, sqlcRow.MeanDistance_2); err != nil {
				return err
			}
			if err := sqlcAssign(&p.HasCooccurrence, sqlcRow.Cooccurs); err != nil {
				return err
			}
			if err := sqlcAssign(&p.TargetPopulation, sqlcRow.Population); err != nil {
				return err
			}
			if err := sqlcAssign(&p.TargetObservationOverflow, sqlcRow.ObservationOverflow); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		p.Eligible = faceReconciliationEligible(p)
		proposals = append(proposals, p)
	}
	if err = err; err != nil {
		return nil, err
	}
	if apply {
		applied := false
		for i, p := range proposals {
			if !p.Eligible {
				continue
			}
			var conflicts bool
			if err = func() error {
				v, err := sqlcQueries(tx).FaceReconciliationApplyConflictArgs(ctx, p.SourcePersonID, p.TargetPersonID, video, model, tenant)
				if err != nil {
					return err
				}
				if err = sqlcAssign(&conflicts, v); err != nil {
					return err
				}
				return nil
			}(); err != nil {
				return nil, err
			}
			if conflicts {
				proposals[i].HasCooccurrence = true
				proposals[i].Eligible = false
				continue
			}
			tag, e := sqlcQueries(tx).FaceReconciliationReconcileAutomaticFaces2Args(ctx, p.SourcePersonID, p.TargetPersonID, video, model, tenant)
			if e != nil {
				return nil, e
			}
			applied = applied || tag > 0
		}
		if applied {
			if err = q.RefreshFaceRepresentatives(ctx, &db.RefreshFaceRepresentativesParams{TenantID: tenant, VideoID: video}); err != nil {
				return nil, err
			}
			if err = q.NotifyVisualChange(ctx); err != nil {
				return nil, err
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return proposals, nil
}

func faceReconciliationEligible(p FaceReconciliationProposal) bool {
	if p.SourceFaces < 5 || p.TargetAnchors < 3 || p.SourceSupported < 5 || p.SourceBins < 3 || p.TargetBins < 2 ||
		p.HasCooccurrence || p.MeanDistance > .4 || p.TargetPopulation > 16 || p.TargetObservationOverflow {
		return false
	}
	return float64(p.SourceSupported)/float64(p.SourceFaces) >= .8 &&
		float64(p.TargetSupported)/float64(p.TargetAnchors) >= .8 &&
		p.NextTargetDistance-p.MeanDistance >= .05
}

const faceReconciliationCandidatesSQL = `
WITH scoped AS (
 SELECT f.id,f.person_id,f.assignment,f.sample_ts,f.box,f.embedding,s.video_id,s.asset_fingerprint
 FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id
 WHERE s.video_id=$3 AND s.model_id=$2 AND s.active AND s.status='succeeded' AND f.eligible AND NOT f.dismissed
 AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$1
), source_people AS (
 SELECT p.id FROM people p JOIN scoped f ON f.person_id=p.id
 WHERE p.merged_into IS NULL AND btrim(p.name)='' AND p.creator_id IS NULL AND NOT p.hidden
 GROUP BY p.id HAVING bool_and(f.assignment='automatic') AND count(*) BETWEEN 5 AND 200
 AND NOT EXISTS(SELECT 1 FROM face_observations other WHERE other.person_id=p.id AND other.assignment='manual')
 AND NOT EXISTS(SELECT 1 FROM face_corrections c JOIN scoped x ON x.person_id=p.id
   WHERE c.video_id=x.video_id AND c.asset_fingerprint=x.asset_fingerprint AND abs(c.sample_ts-x.sample_ts)<0.001 AND c.box=x.box)
 ORDER BY p.id LIMIT 16
), source_ranked AS (
 SELECT f.*,row_number() OVER(PARTITION BY f.person_id ORDER BY f.sample_ts,f.id) AS rn FROM scoped f JOIN source_people sp ON sp.id=f.person_id
), source_obs AS (SELECT * FROM source_ranked WHERE rn<=200), target_population_rows AS (
 SELECT p.id,count(*) FILTER(WHERE f.assignment='manual')::int AS anchor_count,count(*)::int AS all_count
 FROM people p JOIN scoped f ON f.person_id=p.id
 WHERE p.merged_into IS NULL AND btrim(p.name)<>'' AND NOT p.hidden AND f.assignment IN ('manual','automatic')
 GROUP BY p.id HAVING count(*) FILTER(WHERE f.assignment='manual')>0
), target_guard AS (
 SELECT count(*)::int AS population,COALESCE(bool_or(anchor_count>100 OR all_count>1000),false) AS observation_overflow FROM target_population_rows
), target_people AS (SELECT id FROM target_population_rows ORDER BY id LIMIT 16), target_ranked AS (
 SELECT f.*,row_number() OVER(PARTITION BY f.person_id ORDER BY f.sample_ts,f.id) AS rn FROM scoped f JOIN target_people tp ON tp.id=f.person_id WHERE f.assignment='manual'
), target_obs AS (SELECT * FROM target_ranked WHERE rn<=100), target_all_ranked AS (
 SELECT f.*,row_number() OVER(PARTITION BY f.person_id ORDER BY f.sample_ts,f.id) AS rn FROM scoped f JOIN target_people tp ON tp.id=f.person_id
), target_all AS (SELECT * FROM target_all_ranked WHERE rn<=1000), pair_distances AS (
 SELECT so.person_id AS source_id,tox.person_id AS target_id,so.id AS source_face,tox.id AS target_face,so.sample_ts AS source_ts,
 tox.sample_ts AS target_ts,(so.embedding <=> tox.embedding)::float8 AS distance FROM source_obs so CROSS JOIN target_obs tox
), source_nearest AS (
 SELECT source_id,target_id,source_face,min(distance)::float8 AS distance,min(source_ts) AS sample_ts FROM pair_distances GROUP BY source_id,target_id,source_face
), target_nearest AS (
 SELECT source_id,target_id,target_face,min(distance)::float8 AS distance FROM pair_distances GROUP BY source_id,target_id,target_face
), cooccurrence AS (
 SELECT so.person_id AS source_id,ta.person_id AS target_id,bool_or(face_box_iou(so.box,ta.box)<0.1) AS cooccurs
 FROM source_obs so JOIN target_all ta ON abs(so.sample_ts-ta.sample_ts)<=0.2 GROUP BY so.person_id,ta.person_id
), source_stats AS (
 SELECT source_id,target_id,count(*)::int AS source_faces,count(*) FILTER(WHERE distance<=0.4)::int AS source_supported,
 count(DISTINCT floor(sample_ts/30)) FILTER(WHERE distance<=0.4)::int AS source_bins,avg(distance)::float8 AS mean_distance FROM source_nearest GROUP BY source_id,target_id
), target_stats AS (
 SELECT t.source_id,t.target_id,count(*)::int AS target_anchors,count(*) FILTER(WHERE t.distance<=0.4)::int AS target_supported,
 count(DISTINCT floor(tox.sample_ts/30)) FILTER(WHERE t.distance<=0.4)::int AS target_bins FROM target_nearest t JOIN target_obs tox ON tox.id=t.target_face GROUP BY t.source_id,t.target_id
), candidates AS (
 SELECT s.source_id,s.target_id,s.source_faces,s.source_supported,s.source_bins,t.target_anchors,t.target_supported,t.target_bins,
 s.mean_distance,COALESCE(c.cooccurs,false) AS cooccurs
 FROM source_stats s JOIN target_stats t USING(source_id,target_id) LEFT JOIN cooccurrence c USING(source_id,target_id)
), ranked AS (SELECT *,row_number() OVER(PARTITION BY source_id ORDER BY mean_distance,target_id) AS rank FROM candidates)
SELECT best.source_id::text,best.target_id::text,best.source_faces,best.source_supported,best.source_bins,best.target_anchors,best.target_supported,best.target_bins,
 best.mean_distance,COALESCE(second.mean_distance,1.0),best.cooccurs,guard.population,guard.observation_overflow
FROM ranked best CROSS JOIN target_guard guard LEFT JOIN ranked second ON second.source_id=best.source_id AND second.rank=2 WHERE best.rank=1
`
