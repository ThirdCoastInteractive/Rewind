-- Queries moved out of internal/db/gpu_used.go.
-- The SQL text matches the previous Go statement.

-- source: setGPUUsedSQL
-- name: SetGPUUsed :exec
INSERT INTO runtime_settings (key, value)
VALUES ('ml.gpu_used_mb', to_jsonb($1::int))
ON CONFLICT (key) DO UPDATE
SET value = EXCLUDED.value, updated_at = now();

-- source: getGPUUsedSQL
-- name: GetGPUUsed :one
SELECT value FROM runtime_settings WHERE key = 'ml.gpu_used_mb';
