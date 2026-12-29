-- Queries moved out of internal/db/ml_peer.go.
-- A peer must be queued and dependency-ready. retry_wait does not yield.

-- source: higherPriorityMLPeerSQL
-- name: HigherPriorityMLPeer :one
SELECT j.id::text, j.kind
FROM ml_jobs j
WHERE j.kind = ANY($1::text[])
  AND j.status = 'queued'
  AND j.retry_at <= now()
  AND j.priority < $2
  AND rewind_ml_dependencies_ready(j.video_id, j.kind, j.input_hash)
  AND NOT EXISTS (SELECT 1 FROM ml_runtime_health h WHERE h.kind=j.kind AND h.retry_at>now())
ORDER BY j.priority, j.id
LIMIT 1;
