-- Queries moved out of internal/clipready/store.go.
-- The SQL text matches the previous Go statement.

-- source: countVideosIngestedSinceSQL
-- name: CountVideosIngestedSince :one
SELECT COUNT(*)
FROM videos v
WHERE v.media <> 'metadata'
  AND v.created_at > $1::timestamptz
  AND (
    $2::uuid IS NULL
    OR EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=$2::uuid)
  )
  AND (
    $3::uuid IS NULL
    OR EXISTS (SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=$3::uuid)
  );
