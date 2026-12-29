-- Queries moved out of internal/vision/face_reconciliation.go.
-- The SQL text matches the previous Go statement.

-- source: faceReconciliationCandidatesSQL
-- name: FaceReconciliationCandidates :many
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
FROM ranked best CROSS JOIN target_guard guard LEFT JOIN ranked second ON second.source_id=best.source_id AND second.rank=2 WHERE best.rank=1;

-- source: faceReconciliationApplyConflictSQL
-- name: FaceReconciliationApplyConflict :one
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
);

-- source: inline:ReconcileAutomaticFaces
-- name: FaceReconciliationReconcileAutomaticFaces :one
SELECT pg_advisory_xact_lock(74823191);

-- source: inline:ReconcileAutomaticFaces
-- name: FaceReconciliationReconcileAutomaticFaces2 :execrows
UPDATE face_observations f SET person_id=$2
				FROM face_index_sets s JOIN videos v ON v.id=s.video_id
				WHERE f.person_id=$1 AND f.set_id=s.id AND s.video_id=$3 AND s.model_id=$4 AND s.active AND s.status='succeeded'
				AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$5
				AND f.assignment='automatic' AND f.eligible AND NOT f.dismissed
				AND EXISTS (
					SELECT 1 FROM face_observations anchor JOIN face_index_sets a_set ON a_set.id=anchor.set_id
					WHERE anchor.person_id=$2 AND anchor.assignment='manual' AND anchor.eligible AND NOT anchor.dismissed
					AND a_set.video_id=$3 AND a_set.model_id=$4 AND a_set.active AND a_set.status='succeeded'
					AND (f.embedding <=> anchor.embedding)<=0.4
				);
