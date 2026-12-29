-- name: RegisterEmbeddingModel :exec
INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES(sqlc.arg(id),sqlc.arg(name),sqlc.arg(revision),sqlc.arg(recipe),512,sqlc.arg(license)) ON CONFLICT DO NOTHING;

-- name: ListVisualCandidates :many
SELECT v.* FROM videos v LEFT JOIN vision_asset_checks a ON a.video_id=v.id AND a.kind='visual_index'
WHERE v.media='file' AND v.duration_seconds>0 AND (a.checked_at IS NULL OR a.checked_at<now()-interval '1 hour')
ORDER BY a.checked_at NULLS FIRST,v.created_at DESC LIMIT 50;

-- name: ListFaceCandidates :many
SELECT v.id
FROM videos v
LEFT JOIN face_index_selections individual ON individual.video_id = v.id
LEFT JOIN face_index_selections channel ON channel.channel_id = v.channel_row_id
LEFT JOIN vision_asset_checks a ON a.video_id = v.id AND a.kind = 'face_index'
WHERE v.media = 'file' AND v.duration_seconds > 0
  AND v.deleted_at IS NULL AND v.storage_purge_claimed_at IS NULL
  AND COALESCE(individual.enabled, channel.enabled, false)
  AND (a.checked_at IS NULL OR a.checked_at < now() - interval '1 hour')
ORDER BY a.checked_at NULLS FIRST, v.created_at DESC LIMIT 50;

-- name: RecordVisionAssetCheck :exec
INSERT INTO vision_asset_checks(video_id,kind) VALUES(sqlc.arg(video_id),sqlc.arg(kind)) ON CONFLICT(video_id,kind) DO UPDATE SET checked_at=now();

-- name: ResumeSelectedFaceJobs :exec
UPDATE ml_jobs j SET status='queued',retry_at=now() FROM videos v WHERE j.video_id=v.id AND j.kind='face_index' AND j.status='paused'
AND v.deleted_at IS NULL AND v.storage_purge_claimed_at IS NULL
AND COALESCE((SELECT enabled FROM face_index_selections WHERE video_id=v.id), (SELECT s.enabled FROM face_index_selections s WHERE s.channel_id=v.channel_row_id), false);

-- name: FaceIndexEnabled :one
SELECT COALESCE((SELECT s.enabled FROM face_index_selections s WHERE s.video_id=sqlc.arg(video_id)), (SELECT s.enabled FROM face_index_selections s JOIN videos v ON v.channel_row_id=s.channel_id WHERE v.id=sqlc.arg(video_id)), false)::boolean;

-- name: AutoSelectFaceVideo :exec
INSERT INTO face_index_selections(video_id,enabled)
SELECT sqlc.arg(video_id),true
WHERE NOT EXISTS (
 SELECT 1 FROM videos v JOIN face_index_selections s ON s.channel_id=v.channel_row_id
 WHERE v.id=sqlc.arg(video_id) AND s.enabled=false
)
ON CONFLICT(video_id) DO NOTHING;

-- name: SelectFaceVideo :exec
INSERT INTO face_index_selections(video_id,enabled) VALUES(sqlc.arg(video_id),sqlc.arg(enabled)) ON CONFLICT(video_id) DO UPDATE SET enabled=EXCLUDED.enabled;

-- name: SelectFaceChannel :exec
INSERT INTO face_index_selections(channel_id,enabled) VALUES(sqlc.arg(channel_id),sqlc.arg(enabled)) ON CONFLICT(channel_id) DO UPDATE SET enabled=EXCLUDED.enabled;

-- name: EnsureVisualIndexSet :one
INSERT INTO visual_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts) VALUES(sqlc.arg(video_id),sqlc.arg(model_id),sqlc.arg(asset_fingerprint),sqlc.arg(interval_seconds),sqlc.arg(start_ts),sqlc.arg(end_ts))
ON CONFLICT(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts) DO UPDATE SET updated_at=now() RETURNING *;

-- name: EnsureFaceIndexSet :one
INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts) VALUES(sqlc.arg(video_id),sqlc.arg(model_id),sqlc.arg(asset_fingerprint),sqlc.arg(interval_seconds),sqlc.arg(start_ts),sqlc.arg(end_ts))
ON CONFLICT(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts) DO UPDATE SET updated_at=now() RETURNING *;

-- name: SaveVisualEmbedding :exec
INSERT INTO visual_frame_embeddings(set_id,sample_index,sample_ts,frame_ref,embedding) VALUES(sqlc.arg(set_id),sqlc.arg(sample_index),sqlc.arg(sample_ts),sqlc.arg(frame_ref),sqlc.arg(embedding)::text::vector) ON CONFLICT DO NOTHING;

-- name: SaveFaceObservation :exec
INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding)
VALUES(sqlc.arg(set_id),sqlc.arg(sample_index),sqlc.arg(face_index),sqlc.arg(sample_ts),sqlc.arg(frame_ref),sqlc.arg(width),sqlc.arg(height),sqlc.arg(box),sqlc.arg(score),sqlc.arg(eligible),sqlc.arg(embedding)::text::vector) ON CONFLICT DO NOTHING;

-- name: AdvanceVisualIndex :exec
UPDATE visual_index_sets SET next_sample=sqlc.arg(next_sample),status=sqlc.arg(status),error=sqlc.arg(error),active=CASE WHEN sqlc.arg(status)::text='succeeded' THEN true ELSE active END,updated_at=now() WHERE id=sqlc.arg(id);

-- name: AdvanceFaceIndex :exec
UPDATE face_index_sets SET next_sample=sqlc.arg(next_sample),status=sqlc.arg(status),error=sqlc.arg(error),active=CASE WHEN sqlc.arg(status)::text='succeeded' THEN true ELSE active END,updated_at=now() WHERE id=sqlc.arg(id);

-- name: RetireVisualIndexes :exec
UPDATE visual_index_sets old SET active=false FROM visual_index_sets current WHERE current.id=sqlc.arg(id) AND old.video_id=current.video_id AND old.id<>current.id AND old.interval_seconds=current.interval_seconds AND old.start_ts=current.start_ts AND old.end_ts=current.end_ts;

-- name: RetireFaceIndexes :exec
UPDATE face_index_sets old SET active=false FROM face_index_sets current WHERE current.id=sqlc.arg(id) AND old.video_id=current.video_id AND old.id<>current.id;

-- name: SearchVisualEmbeddings :many
SELECT v.id AS video_id,v.title,v.uploader,e.sample_ts,e.frame_ref,(1-(e.embedding <=> sqlc.arg(embedding)::text::vector))::float8 AS similarity,s.next_sample,s.interval_seconds,s.start_ts,s.end_ts,s.status
FROM visual_frame_embeddings e JOIN visual_index_sets s ON s.id=e.set_id JOIN videos v ON v.id=s.video_id LEFT JOIN channels c ON c.id=v.channel_row_id
WHERE s.model_id=sqlc.arg(model_id) AND (s.active OR NOT EXISTS(SELECT 1 FROM visual_index_sets a WHERE a.video_id=s.video_id AND a.active))
AND (sqlc.narg(video_id)::uuid IS NULL OR v.id=sqlc.narg(video_id))
AND (sqlc.narg(channel_id)::uuid IS NULL OR v.channel_row_id=sqlc.narg(channel_id))
AND (sqlc.narg(creator_id)::uuid IS NULL OR c.creator_id=sqlc.narg(creator_id))
ORDER BY e.embedding <=> sqlc.arg(embedding)::text::vector LIMIT sqlc.arg(candidate_limit);

-- name: CreateVisualReference :one
INSERT INTO visual_references(owner_id,model_id,embedding) VALUES(sqlc.arg(owner_id),sqlc.arg(model_id),sqlc.arg(embedding)::text::vector) RETURNING id,expires_at;

-- name: GetVisualReference :one
SELECT model_id,embedding::text AS embedding FROM visual_references WHERE id=sqlc.arg(id) AND owner_id=sqlc.arg(owner_id) AND expires_at>now();

-- name: ListVideoFaces :many
SELECT f.id,f.sample_ts,f.frame_ref,f.width,f.height,f.box,f.score,f.eligible,f.person_id,f.assignment,p.name,s.video_id
FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id LEFT JOIN people p ON p.id=f.person_id
WHERE NOT f.dismissed AND (s.active OR NOT EXISTS(SELECT 1 FROM face_index_sets a WHERE a.video_id=s.video_id AND a.active))
AND (sqlc.narg(video_id)::uuid IS NULL OR s.video_id=sqlc.narg(video_id))
AND (sqlc.narg(person_id)::uuid IS NULL OR f.person_id=sqlc.narg(person_id))
AND (sqlc.narg(channel_id)::uuid IS NULL OR EXISTS(SELECT 1 FROM videos v WHERE v.id=s.video_id AND v.channel_row_id=sqlc.narg(channel_id)))
AND (sqlc.narg(start_ts)::float8 IS NULL OR f.sample_ts>=sqlc.narg(start_ts))
AND (sqlc.narg(end_ts)::float8 IS NULL OR f.sample_ts<=sqlc.narg(end_ts))
ORDER BY s.video_id,f.sample_ts,f.id LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: QueueVisualRange :one
INSERT INTO ml_jobs(video_id,kind,priority,transcript_hash,model_digest,prompt_version,checkpoint)
VALUES(sqlc.arg(video_id),'visual_index',300,sqlc.arg(asset_fingerprint),sqlc.arg(model_id),sqlc.arg(recipe),sqlc.arg(checkpoint))
ON CONFLICT(video_id,kind,transcript_hash,model_digest,prompt_version,input_hash) DO UPDATE SET retry_at=now(),status=CASE WHEN ml_jobs.status IN ('failed','waiting_assets','waiting_model') THEN 'queued' ELSE ml_jobs.status END
RETURNING id;

-- name: SearchPeople :many
SELECT p.*,f.frame_ref,s.video_id,f.sample_ts FROM people p LEFT JOIN face_observations f ON f.id=p.representative_id LEFT JOIN face_index_sets s ON s.id=f.set_id
WHERE p.merged_into IS NULL AND (NOT p.hidden OR sqlc.arg(include_hidden)::boolean) AND p.name ILIKE '%'||sqlc.arg(query)::text||'%' ORDER BY p.name,p.id LIMIT 100;

-- name: CreatePerson :one
INSERT INTO people(name,representative_id) VALUES(sqlc.arg(name),sqlc.narg(representative_id)) RETURNING *;

-- name: UpdatePerson :one
UPDATE people SET name=COALESCE(sqlc.narg(name),name),hidden=COALESCE(sqlc.narg(hidden),hidden),creator_id=COALESCE(sqlc.narg(creator_id),creator_id),
representative_id=COALESCE(sqlc.narg(representative_id),representative_id),revision=revision+1 WHERE id=sqlc.arg(id) AND revision=sqlc.arg(revision) AND merged_into IS NULL RETURNING *;

-- name: FaceIndexHasEligibleFaces :one
SELECT EXISTS(SELECT 1 FROM face_observations WHERE set_id=$1 AND eligible AND NOT dismissed);

-- name: ListUngroupedFaces :many
SELECT id,embedding::text AS embedding
FROM face_observations
WHERE set_id=sqlc.arg(set_id) AND eligible AND NOT dismissed AND person_id IS NULL
  AND assignment='unassigned' AND grouping_checked_at IS NULL
ORDER BY sample_index,face_index LIMIT sqlc.arg(batch_limit)::int;

-- Nearest assigned faces of this model. HNSW is used only for ORDER BY distance LIMIT.
-- The model filter has to be an index qual: a join does not keep iterative_scan walking
-- past other models. Callers discourage bitmap scans and sorts, or Postgres walks
-- every assigned face of those sets and sorts. iterative_scan is set in this statement
-- because a filtered HNSW scan stops early without it.
-- name: FacePersonCandidates :many
WITH configured AS MATERIALIZED (
 SELECT set_config('hnsw.iterative_scan', 'strict_order', true) AS scan,
        set_config('hnsw.ef_search', '100', true) AS ef,
        set_config('hnsw.max_scan_tuples', '60000', true) AS cap
),
sets AS MATERIALIZED (
 SELECT COALESCE(array_agg(s.id), '{}'::uuid[]) AS ids
 FROM face_index_sets s
 JOIN videos v ON v.id = s.video_id
 WHERE s.model_id = sqlc.arg(model_id)
   AND s.active AND s.status = 'succeeded'
   AND v.deleted_at IS NULL
   AND COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(tenant_id)
),
knn AS MATERIALIZED (
 SELECT f.person_id,
        (f.embedding <=> sqlc.arg(embedding)::text::vector)::float8 AS distance
 FROM face_observations f
 WHERE f.person_id IS NOT NULL
   AND f.eligible AND NOT f.dismissed
   AND f.set_id = ANY ((SELECT ids FROM sets)::uuid[])
   AND (SELECT scan FROM configured) IS NOT NULL
 ORDER BY f.embedding <=> sqlc.arg(embedding)::text::vector
 LIMIT sqlc.arg(match_limit)::int
),
window_state AS (
 SELECT (count(*) = sqlc.arg(match_limit)::int AND COALESCE(max(distance), 1) <= 0.4) AS saturated
 FROM knn
),
grouped AS (
 SELECT knn.person_id, min(knn.distance)::float8 AS distance
 FROM knn
 JOIN people p ON p.id = knn.person_id AND p.merged_into IS NULL
 WHERE knn.distance <= 0.4
 GROUP BY knn.person_id
 ORDER BY distance, knn.person_id
 LIMIT 2
)
SELECT grouped.person_id, grouped.distance, window_state.saturated
FROM window_state
LEFT JOIN grouped ON true
ORDER BY grouped.distance NULLS LAST, grouped.person_id;

-- name: SimilarPeopleForPerson :many
WITH source_observations AS (
 SELECT f.embedding
 FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id
 WHERE f.person_id=sqlc.arg(person_id) AND f.eligible AND NOT f.dismissed
 AND s.model_id=sqlc.arg(model_id) AND s.active AND s.status='succeeded' AND v.deleted_at IS NULL
 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=sqlc.arg(tenant_id)
), candidate_distances AS (
 SELECT p.id AS person_id,p.name,(source.embedding <=> f.embedding)::float8 AS distance
 FROM source_observations source
 JOIN face_observations f ON f.person_id IS NOT NULL
 JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id JOIN people p ON p.id=f.person_id
 WHERE p.id<>sqlc.arg(person_id) AND p.merged_into IS NULL AND NOT p.hidden AND f.eligible AND NOT f.dismissed
 AND s.model_id=sqlc.arg(model_id) AND s.active AND s.status='succeeded' AND v.deleted_at IS NULL
 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=sqlc.arg(tenant_id)
), nearest_per_person AS (
 SELECT person_id,name,min(distance)::float8 AS distance FROM candidate_distances GROUP BY person_id,name
)
SELECT person_id,name,distance FROM nearest_per_person WHERE distance<=0.4 ORDER BY distance,person_id LIMIT 6;

-- Same index shape as FacePersonCandidates, over unassigned faces. saturated is true when
-- the limit was filled entirely inside the 0.4 radius, so the count is a lower bound.
-- name: FaceSupportCount :one
WITH configured AS MATERIALIZED (
 SELECT set_config('hnsw.iterative_scan', 'strict_order', true) AS scan,
        set_config('hnsw.ef_search', '100', true) AS ef,
        set_config('hnsw.max_scan_tuples', '60000', true) AS cap
),
sets AS MATERIALIZED (
 SELECT COALESCE(array_agg(s.id), '{}'::uuid[]) AS ids
 FROM face_index_sets s
 JOIN videos v ON v.id = s.video_id
 WHERE s.model_id = sqlc.arg(model_id)
   AND s.active AND s.status = 'succeeded'
   AND v.deleted_at IS NULL
   AND COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(tenant_id)
),
knn AS MATERIALIZED (
 SELECT f.set_id, f.sample_ts,
        (f.embedding <=> sqlc.arg(embedding)::text::vector)::float8 AS distance
 FROM face_observations f
 WHERE f.person_id IS NULL
   AND f.assignment = 'unassigned'
   AND f.eligible AND NOT f.dismissed
   AND f.set_id = ANY ((SELECT ids FROM sets)::uuid[])
   AND (SELECT scan FROM configured) IS NOT NULL
 ORDER BY f.embedding <=> sqlc.arg(embedding)::text::vector
 LIMIT sqlc.arg(match_limit)::int
)
SELECT (
 SELECT count(DISTINCT (s.video_id, floor(knn.sample_ts / 30)))::int
 FROM knn
 JOIN face_index_sets s ON s.id = knn.set_id
 WHERE knn.distance <= 0.4
) AS support,
(
 SELECT count(*) = sqlc.arg(match_limit)::int AND COALESCE(max(knn.distance), 1) <= 0.4
 FROM knn
) AS saturated;

-- name: AssignAutomaticFace :exec
UPDATE face_observations SET person_id=sqlc.arg(person_id),assignment='automatic' WHERE id=sqlc.arg(id) AND assignment='unassigned' AND NOT dismissed;

-- name: GetFaceObservation :one
SELECT f.id,f.set_id,f.sample_ts,f.box,f.person_id,s.video_id,s.asset_fingerprint FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id WHERE f.id=sqlc.arg(id);

-- name: CorrectFace :exec
UPDATE face_observations SET person_id=sqlc.narg(person_id),dismissed=sqlc.arg(dismissed),assignment='manual' WHERE id=sqlc.arg(id);

-- name: SaveFaceCorrection :exec
INSERT INTO face_corrections(video_id,asset_fingerprint,sample_ts,box,person_id,dismissed) VALUES(sqlc.arg(video_id),sqlc.arg(asset_fingerprint),sqlc.arg(sample_ts),sqlc.arg(box),sqlc.narg(person_id),sqlc.arg(dismissed))
ON CONFLICT(video_id,asset_fingerprint,sample_ts,box) DO UPDATE SET person_id=EXCLUDED.person_id,dismissed=EXCLUDED.dismissed,updated_at=now();

-- name: RestoreFaceCorrections :exec
WITH matches AS (
SELECT f.id,c.person_id,c.dismissed,row_number() OVER(PARTITION BY f.id ORDER BY face_box_iou(c.box,f.box) DESC,c.updated_at DESC) AS n
FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN face_corrections c ON c.video_id=s.video_id AND c.asset_fingerprint=s.asset_fingerprint
WHERE s.id=sqlc.arg(set_id) AND abs(c.sample_ts-f.sample_ts)<0.2 AND face_box_iou(c.box,f.box)>0.5
)
UPDATE face_observations f SET person_id=m.person_id,dismissed=m.dismissed,assignment='manual' FROM matches m WHERE f.id=m.id AND m.n=1;

-- name: MarkFaceGroupingChecked :exec
UPDATE face_observations SET grouping_checked_at=now() WHERE id=sqlc.arg(id);

-- name: MergePersonObservations :exec
UPDATE face_observations SET person_id=sqlc.arg(target_id),assignment='manual' WHERE person_id=sqlc.arg(source_id);

-- name: MergePersonCorrections :exec
UPDATE face_corrections SET person_id=sqlc.arg(target_id) WHERE person_id=sqlc.arg(source_id);

-- name: MarkPersonMerged :exec
UPDATE people SET merged_into=sqlc.arg(target_id),revision=revision+1 WHERE id=sqlc.arg(source_id) AND merged_into IS NULL;

-- name: ListVisualProgress :many
SELECT video_id,'visual'::text AS kind,status,next_sample,interval_seconds,start_ts,end_ts,error,updated_at FROM visual_index_sets
 ORDER BY updated_at DESC LIMIT 100;

-- name: NotifyVisualChange :exec
SELECT pg_notify('visual_changed','');

-- name: GetFaceDimensions :one
SELECT width,height FROM face_observations WHERE id=sqlc.arg(id);

-- name: ListVisionVideos :many
SELECT id,title AS label FROM videos WHERE media='file' AND (title ILIKE '%'||sqlc.arg(query)::text||'%' OR uploader ILIKE '%'||sqlc.arg(query)::text||'%') ORDER BY created_at DESC LIMIT 200;

-- These lists are filters over the visual index, not a dump of every channel in the archive.
-- name: ListVisionChannels :many
SELECT c.id, btrim(c.uploader) AS label
FROM channels c
WHERE nullif(btrim(c.uploader), '') IS NOT NULL
  AND position('://' IN btrim(c.uploader)) = 0
  AND EXISTS (
    SELECT 1
    FROM videos v
    JOIN visual_index_sets s ON s.video_id = v.id AND s.active
    WHERE v.channel_row_id = c.id
  )
ORDER BY label
LIMIT 200;

-- These lists are filters over the visual index, not a dump of every channel in the archive.
-- name: ListVisionCreators :many
SELECT r.id, btrim(r.name) AS label
FROM creators r
WHERE nullif(btrim(r.name), '') IS NOT NULL
  AND position('://' IN btrim(r.name)) = 0
  AND EXISTS (
    SELECT 1
    FROM channels c
    JOIN videos v ON v.channel_row_id = c.id
    JOIN visual_index_sets s ON s.video_id = v.id AND s.active
    WHERE c.creator_id = r.id
  )
ORDER BY label
LIMIT 200;

-- name: GetActiveVisualIndexSet :one
SELECT * FROM visual_index_sets
WHERE video_id = sqlc.arg(video_id) AND status = 'succeeded' AND active
ORDER BY updated_at DESC
LIMIT 1;

-- name: GetActiveFaceIndexSummary :one
SELECT s.id,
       s.status::text AS status,
       (SELECT count(*)::bigint FROM face_observations f WHERE f.set_id = s.id AND NOT f.dismissed) AS face_count
FROM face_index_sets s
WHERE s.video_id = sqlc.arg(video_id) AND s.active AND s.status = 'succeeded'
ORDER BY s.updated_at DESC
LIMIT 1;

-- name: ListVisualSampleDistances :many
SELECT b.sample_ts::float8 AS sample_ts, (a.embedding <=> b.embedding)::float8 AS distance
FROM visual_frame_embeddings a
JOIN visual_frame_embeddings b ON b.set_id = a.set_id AND b.sample_index = a.sample_index + 1
WHERE a.set_id = sqlc.arg(set_id)
ORDER BY b.sample_index;

-- name: SetPersonRepresentative :execrows
UPDATE people p SET representative_id=sqlc.arg(face_id),revision=revision+1
WHERE p.id=sqlc.arg(person_id) AND p.merged_into IS NULL AND EXISTS(
 SELECT 1 FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id
 WHERE f.id=sqlc.arg(face_id) AND f.person_id=p.id AND f.eligible AND NOT f.dismissed AND s.active AND s.status='succeeded' AND v.deleted_at IS NULL
);

-- Repair people affected by this video, including representatives from retired
-- sets. A replacement may come from any current index in the same tenant.
-- name: RefreshFaceRepresentatives :exec
WITH video_faces AS MATERIALIZED (
 SELECT f.id,f.person_id FROM face_index_sets s JOIN face_observations f ON f.set_id=s.id
 WHERE s.video_id=sqlc.arg(video_id)
), video_people AS MATERIALIZED (
 SELECT person_id AS id FROM video_faces WHERE person_id IS NOT NULL
 UNION
 SELECT p.id FROM video_faces f JOIN people p ON p.representative_id=f.id
), needs_repair AS MATERIALIZED (
 SELECT p.id FROM video_people scoped JOIN people p ON p.id=scoped.id
 WHERE p.merged_into IS NULL AND (p.representative_id IS NULL OR NOT EXISTS(
  SELECT 1 FROM face_observations old_face
  JOIN face_index_sets old_set ON old_set.id=old_face.set_id
  JOIN videos old_video ON old_video.id=old_set.video_id
  WHERE old_face.id=p.representative_id AND old_face.person_id=p.id
  AND old_face.eligible AND NOT old_face.dismissed AND old_set.active
  AND old_set.status='succeeded' AND old_video.deleted_at IS NULL
  AND COALESCE(old_video.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=sqlc.arg(tenant_id)
 ))
)
UPDATE people p SET representative_id=replacement.id,revision=revision+1
FROM needs_repair affected_person
JOIN LATERAL (
 SELECT f.id FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id
 WHERE f.person_id=affected_person.id AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=sqlc.arg(tenant_id)
 AND v.deleted_at IS NULL AND s.active AND s.status='succeeded' AND f.eligible AND NOT f.dismissed
 ORDER BY f.score DESC,s.updated_at DESC,f.sample_ts,f.id LIMIT 1
) replacement ON true
WHERE p.id=affected_person.id AND p.merged_into IS NULL;

-- name: GetActivePerson :one
SELECT * FROM people WHERE id=sqlc.arg(id) AND merged_into IS NULL FOR UPDATE;

-- name: SaveMergedFaceCorrections :exec
INSERT INTO face_corrections(video_id,asset_fingerprint,sample_ts,box,person_id,dismissed)
SELECT s.video_id,s.asset_fingerprint,f.sample_ts,f.box,sqlc.arg(target_id),f.dismissed FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id WHERE f.person_id=sqlc.arg(source_id)
ON CONFLICT(video_id,asset_fingerprint,sample_ts,box) DO UPDATE SET person_id=EXCLUDED.person_id,updated_at=now();

-- name: RestoreNamedFaceAssignments :exec
-- Carry a named identity across model recipes by the same source frame and box,
-- never by comparing embeddings from different models. Manual corrections run next.
WITH matches AS (
 SELECT f.id,old.person_id,row_number() OVER(PARTITION BY f.id ORDER BY face_box_iou(f.box,old.box) DESC,old.id) AS rank
 FROM face_observations f JOIN face_index_sets current ON current.id=f.set_id
 JOIN face_index_sets prior ON prior.video_id=current.video_id AND prior.asset_fingerprint=current.asset_fingerprint
 AND prior.id<>current.id AND prior.active AND prior.status='succeeded'
 JOIN face_observations old ON old.set_id=prior.id AND old.person_id IS NOT NULL AND NOT old.dismissed
 JOIN people p ON p.id=old.person_id AND p.merged_into IS NULL AND NOT p.hidden AND btrim(p.name)<>''
 WHERE current.id=sqlc.arg(set_id) AND f.assignment='unassigned' AND f.person_id IS NULL AND NOT f.dismissed
 AND abs(f.sample_ts-old.sample_ts)<0.2 AND face_box_iou(f.box,old.box)>0.5
), unambiguous AS (SELECT id FROM matches GROUP BY id HAVING count(DISTINCT person_id)=1)
UPDATE face_observations f SET person_id=m.person_id,assignment='automatic'
FROM matches m JOIN unambiguous u ON u.id=m.id WHERE f.id=m.id AND m.rank=1;
