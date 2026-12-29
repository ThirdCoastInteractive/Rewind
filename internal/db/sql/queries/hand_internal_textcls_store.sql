-- Queries moved out of internal/textcls/store.go.
-- The SQL text matches the previous Go statement.

-- source: inline:CommentBatchHashForVideo
-- name: StoreCommentBatchHashForVideo :one
SELECT MAX(updated_at), COUNT(*)::bigint
FROM video_comments
WHERE video_id = $1;

-- source: inline:ListUnscoredCommentsForVideo
-- name: StoreListUnscoredCommentsForVideo :many
SELECT c.id, COALESCE(c.text, '')
FROM video_comments c
LEFT JOIN comment_scores s ON s.comment_id = c.id
WHERE c.video_id = $1
  AND (s.comment_id IS NULL OR s.model_digest IS DISTINCT FROM $2)
ORDER BY c.created_at;

-- source: inline:UpsertCommentScore
-- name: StoreUpsertCommentScore :exec
INSERT INTO comment_scores(comment_id, model_digest, sentiment, toxicity, labels, scored_at)
VALUES($1, $2, $3, $4, $5::jsonb, now())
ON CONFLICT (comment_id) DO UPDATE SET
    model_digest = EXCLUDED.model_digest,
    sentiment = EXCLUDED.sentiment,
    toxicity = EXCLUDED.toxicity,
    labels = EXCLUDED.labels,
    scored_at = now();

-- source: inline:ListVideosNeedingCommentClassify
-- name: StoreListVideosNeedingCommentClassify :many
SELECT DISTINCT c.video_id
FROM video_comments c
LEFT JOIN comment_scores s ON s.comment_id = c.id
WHERE s.comment_id IS NULL OR s.model_digest IS DISTINCT FROM $1
ORDER BY c.video_id
LIMIT $2;

-- source: inline:ListContextWindowsForSpeechTone
-- name: StoreListContextWindowsForSpeechTone :many
SELECT cw.set_id, cw.start_ts, cw.end_ts,
       trim(both FROM concat_ws(' ', COALESCE(cw.title, ''), COALESCE(cw.summary, ''), COALESCE(cw.transcript_cue_evidence::text, '')))
FROM context_windows cw
JOIN context_window_sets s ON s.id = cw.set_id
WHERE cw.video_id = $1
  AND s.status = 'succeeded'
  AND NOT cw.stale
ORDER BY cw.start_ts, cw.end_ts;

-- source: inline:UpsertSpeechScore
-- name: StoreUpsertSpeechScore :exec
INSERT INTO speech_scores(video_id, set_id, start_ts, end_ts, model_digest, sentiment, toxicity, labels, scored_at)
VALUES($1, $2, $3, $4, $5, $6, $7, $8::jsonb, now());

-- source: inline:ListVideosNeedingSpeechTone
-- name: StoreListVideosNeedingSpeechTone :many
SELECT t.video_id
FROM video_transcripts t
WHERE NOT EXISTS (
    SELECT 1 FROM speech_scores s
    WHERE s.video_id = t.video_id AND s.model_digest = $1
)
ORDER BY t.video_id
LIMIT $2;
