-- Queries moved out of internal/vision/unnamed_faces.go.

-- source: unnamedFacePairSQL
-- name: UnnamedFacePair :one
WITH local_people AS MATERIALIZED (
 SELECT DISTINCT f.person_id FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id
 JOIN videos v ON v.id=s.video_id
 WHERE s.video_id=$3 AND s.model_id=$2 AND s.active AND s.status='succeeded'
 AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$1
 AND f.person_id IS NOT NULL
 -- A 129th person rules out this video. No need to enumerate the rest.
 LIMIT 129
), candidates AS MATERIALIZED (
 SELECT p.id FROM people p JOIN local_people l ON l.person_id=p.id
 WHERE (SELECT count(*) FROM local_people) BETWEEN 2 AND 128
 AND p.merged_into IS NULL AND btrim(p.name)='' AND NOT p.hidden AND p.creator_id IS NULL
 AND COALESCE(p.wiki_slug,'')='' AND cardinality(p.aliases)=0
 AND NOT EXISTS(SELECT 1 FROM person_aliases a WHERE a.person_id=p.id)
 AND NOT EXISTS(SELECT 1 FROM person_shows a WHERE a.person_id=p.id)
 AND NOT EXISTS(SELECT 1 FROM voice_profiles a WHERE a.person_id=p.id)
 AND NOT EXISTS(SELECT 1 FROM video_speaker_identities a WHERE a.person_id=p.id)
 AND NOT EXISTS(SELECT 1 FROM speaker_match_proposals a WHERE a.person_id=p.id)
 AND NOT EXISTS(SELECT 1 FROM speaker_match_rejections a WHERE a.person_id=p.id)
 AND NOT EXISTS(SELECT 1 FROM face_corrections a WHERE a.person_id=p.id)
 AND NOT EXISTS(SELECT 1 FROM face_observations a WHERE a.person_id=p.id AND (a.assignment<>'automatic' OR a.dismissed))
), supported AS MATERIALIZED (
 -- Count only active evidence. A 2001st observation disqualifies the
 -- entire identity, never truncate an accepted group. Keep embeddings
 -- and boxes out of this pass, including for the busiest identities.
 SELECT p.id, count(*) AS sample_count, array_agg(DISTINCT a.set_id) AS set_ids
 FROM candidates p CROSS JOIN LATERAL (
  SELECT f.set_id, f.sample_ts, f.eligible, s.video_id
  FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id AND s.active
  WHERE f.person_id=p.id
  LIMIT 2001
 ) a
 GROUP BY p.id
 HAVING count(*) BETWEEN 3 AND 2000 AND bool_and(a.eligible)
 AND count(DISTINCT (a.video_id,floor(a.sample_ts/30)))>=3
), qualified AS MATERIALIZED (
 -- Validate every active set. One incompatible source disqualifies
 -- the entire identity, even when the local observations are valid.
 SELECT g.id,g.set_ids,g.sample_count FROM supported g
 WHERE NOT EXISTS (
  SELECT 1 FROM unnest(g.set_ids) AS k(set_id)
  JOIN face_index_sets s ON s.id=k.set_id JOIN videos v ON v.id=s.video_id
  WHERE s.model_id<>$2 OR s.status<>'succeeded' OR v.deleted_at IS NOT NULL
    OR COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)<>$1
 )
), groups AS MATERIALIZED (
 -- The active samples form a subset of all assignments. Equal counts
 -- prove it is the entire group. Any subset or dirty entry uses live data.
 SELECT p.id AS person_id, coalesce(c.center,(
   SELECT avg(f.embedding) FROM face_observations f
   WHERE f.person_id=p.id AND f.set_id=ANY(p.set_ids)
 )) AS center
 FROM qualified p LEFT JOIN face_group_centers c
 ON c.person_id=p.id AND c.sample_count=p.sample_count
 WHERE (SELECT count(*) FROM qualified)>=2
), pairs AS MATERIALIZED (
 SELECT a.person_id AS source,b.person_id AS target,a.center AS source_center,b.center AS target_center,
 (a.center <=> b.center) AS distance
 FROM groups a JOIN groups b ON a.person_id>b.person_id
 WHERE (a.center <=> b.center)<=0.15
 ORDER BY distance,a.person_id,b.person_id LIMIT 16
), participants AS (
 SELECT source AS id FROM pairs UNION SELECT target AS id FROM pairs
), observations AS MATERIALIZED (
 -- Only the shortlisted pairs require individual outlier and overlap tests.
 SELECT f.person_id,f.sample_ts,f.box,f.embedding,s.video_id,s.asset_fingerprint
 FROM participants a JOIN qualified p ON p.id=a.id
 JOIN face_observations f ON f.person_id=p.id AND f.set_id=ANY(p.set_ids)
 JOIN face_index_sets s ON s.id=f.set_id
)
SELECT pair.source,pair.target FROM pairs pair
WHERE NOT EXISTS(SELECT 1 FROM observations f WHERE f.person_id=pair.source AND (f.embedding <=> pair.target_center)>0.25)
 AND NOT EXISTS(SELECT 1 FROM observations f WHERE f.person_id=pair.target AND (f.embedding <=> pair.source_center)>0.25)
 AND NOT EXISTS(
  SELECT 1 FROM observations a JOIN observations b ON a.video_id=b.video_id
  AND a.asset_fingerprint=b.asset_fingerprint AND abs(a.sample_ts-b.sample_ts)<=0.2
  WHERE a.person_id=pair.source AND b.person_id=pair.target AND face_box_iou(a.box,b.box)<0.1 OFFSET 0)
 -- Include historical observations for correction checks. Keep the
 -- pair lookup inside the subquery to avoid probing every corrected set.
 AND NOT EXISTS(
  SELECT 1 FROM (
   SELECT set_id,sample_ts,box FROM face_observations
   WHERE person_id IN (pair.source,pair.target) OFFSET 0
  ) f JOIN face_index_sets s ON s.id=f.set_id
  JOIN face_corrections c ON c.video_id=s.video_id AND c.asset_fingerprint=s.asset_fingerprint
  AND abs(c.sample_ts-f.sample_ts)<0.2 AND face_box_iou(c.box,f.box)>0.5
  OFFSET 0)
ORDER BY pair.distance,pair.source,pair.target LIMIT 1;

-- source: inline:ReconcileUnnamedFaces
-- name: UnnamedFacesReconcileUnnamedFaces :one
SELECT p.id FROM people p WHERE p.id IN (
		SELECT f.person_id FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id
		JOIN videos v ON v.id=s.video_id WHERE s.video_id=$1 AND s.model_id=$2 AND s.active AND f.person_id IS NOT NULL
		AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3
	) ORDER BY p.id FOR UPDATE;

-- source: inline:ReconcileUnnamedFaces
-- name: UnnamedFacesReconcileUnnamedFaces2 :exec
UPDATE face_observations f SET person_id=$2
			FROM face_index_sets s JOIN videos v ON v.id=s.video_id
			WHERE f.person_id=$1 AND f.set_id=s.id AND s.active AND s.status='succeeded'
			AND s.model_id=$3 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$4
			AND f.assignment='automatic';

-- name: RefreshFaceGroupCenters :one
SELECT refresh_face_group_centers(sqlc.arg(batch_size)::integer)::integer;
