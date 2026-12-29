-- InsertDomainEvent appends one outbound event. video_id may be null.
-- name: InsertDomainEvent :one
INSERT INTO domain_events (type, video_id, data)
VALUES (sqlc.arg(type), sqlc.narg(video_id), sqlc.arg(data)::jsonb)
RETURNING id, type, created_at, video_id, data;

-- InsertReadyForClipping records the one clipping-ready event for a video.
-- A second finish of the same video does not emit again. No row means it
-- was already recorded.
-- name: InsertReadyForClipping :one
INSERT INTO domain_events (type, video_id, data)
VALUES ('video.ready_for_clipping', sqlc.arg(video_id), sqlc.arg(data)::jsonb)
ON CONFLICT (video_id) WHERE type = 'video.ready_for_clipping' AND video_id IS NOT NULL
DO NOTHING
RETURNING id, type, created_at, video_id, data;

-- InsertEpisodeReady records the completed episode event once per video.
-- The partial unique index makes concurrent archive/transcription completion safe.
-- name: InsertEpisodeReady :one
INSERT INTO domain_events (type, video_id, data)
VALUES ('episode.ready', sqlc.arg(video_id), sqlc.arg(data)::jsonb)
ON CONFLICT (video_id) WHERE type = 'episode.ready' AND video_id IS NOT NULL
DO NOTHING
RETURNING id, type, created_at, video_id, data;

-- ListDomainEvents returns events after the cursor.
-- after_id empty means strictly after since. A full page passes the last id
-- so rows that share since are not skipped or repeated forever.
-- name: ListDomainEvents :many
SELECT id, type, created_at, video_id, data
FROM domain_events
WHERE (
    (
        sqlc.narg(after_id)::uuid IS NULL
        AND created_at > sqlc.arg(since)
    ) OR (
        sqlc.narg(after_id)::uuid IS NOT NULL
        AND (created_at, id) > (sqlc.arg(since)::timestamptz, sqlc.narg(after_id)::uuid)
    )
)
AND (
    cardinality(COALESCE(sqlc.arg(types)::text[], '{}'::text[])) = 0
    OR type = ANY(COALESCE(sqlc.arg(types)::text[], '{}'::text[]))
)
ORDER BY created_at, id
LIMIT sqlc.arg(row_limit);

-- GetVideoAnalysisSubject is the creator policy and the fields a video.created
-- payload needs. Show creator wins over the channel's creator. A video with
-- no creator uses the table defaults (auto, fresh priority, transcript and speakers).
-- name: GetVideoAnalysisSubject :one
SELECT
    v.id,
    v.title,
    v.src,
    v.duration_seconds,
    v.upload_date,
    v.channel_row_id,
    COALESCE(c.auto_analyze, true) AS auto_analyze,
    COALESCE(c.analyze_priority, 40)::integer AS analyze_priority,
    COALESCE(c.analyses, '{transcribe,diarize}'::text[]) AS analyses,
    c.id AS policy_creator_id,
    (v.media <> 'metadata' AND NULLIF(v.video_path,'') IS NOT NULL)::bool AS playable,
    EXISTS (SELECT 1 FROM face_index_sets s JOIN face_observations f ON f.set_id=s.id
        WHERE s.video_id=v.id AND s.active AND s.status='succeeded' AND NOT f.dismissed) AS face_data_available
FROM videos v
LEFT JOIN LATERAL (
    SELECT show_creator_id FROM effective_video_shows
    WHERE video_id=v.id ORDER BY created_at NULLS LAST,show_creator_id LIMIT 1
) effective ON true
LEFT JOIN creators c ON c.id = effective.show_creator_id
WHERE v.id = sqlc.arg(video_id);

-- ListVideosIngestedSince lists archived files that landed after the cursor.
-- creator_id matches the channel creator or the show. show matches the channel
-- creator or the show, the same rows creator_id matches for that id.
-- name: ListVideosIngestedSince :many
SELECT
    v.id,
    v.title,
    v.src,
    v.created_at,
    v.upload_date,
    v.duration_seconds,
    v.channel_row_id,
    effective.show_creator_id AS show_creator_id,
    ch.creator_id AS channel_creator_id
FROM videos v
LEFT JOIN channels ch ON ch.id = v.channel_row_id
LEFT JOIN LATERAL (
    SELECT show_creator_id FROM effective_video_shows
    WHERE video_id=v.id ORDER BY created_at NULLS LAST,show_creator_id LIMIT 1
) effective ON true
WHERE v.media <> 'metadata'
  AND (
    (
        sqlc.narg(after_id)::uuid IS NULL
        AND v.created_at > sqlc.arg(since)
    ) OR (
        sqlc.narg(after_id)::uuid IS NOT NULL
        AND (v.created_at, v.id) > (sqlc.arg(since)::timestamptz, sqlc.narg(after_id)::uuid)
    )
  )
  AND (
    sqlc.narg(creator_id)::uuid IS NULL
    OR EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=sqlc.narg(creator_id)::uuid)
  )
  AND (
    sqlc.narg(show_creator_id)::uuid IS NULL
    OR EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=sqlc.narg(show_creator_id)::uuid)
  )
  AND (NOT sqlc.arg(require_clip_data)::bool OR (
    v.media <> 'metadata' AND NULLIF(v.video_path,'') IS NOT NULL
    AND EXISTS (SELECT 1 FROM video_transcripts t WHERE t.video_id=v.id)
    AND EXISTS (SELECT 1 FROM context_windows w WHERE w.video_id=v.id AND NOT w.stale)
    AND EXISTS (SELECT 1 FROM face_index_sets s WHERE s.video_id=v.id AND s.active AND s.status='succeeded')
  ))
ORDER BY v.created_at, v.id
LIMIT sqlc.arg(row_limit);

-- UpdateCreatorAnalysis saves auto-clip defaults for one active creator.
-- name: UpdateCreatorAnalysis :one
UPDATE creators
SET auto_analyze = sqlc.arg(auto_analyze),
    analyze_priority = sqlc.arg(analyze_priority),
    analyses = sqlc.arg(analyses),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND archived_at IS NULL
RETURNING id, auto_analyze, analyze_priority, analyses;
