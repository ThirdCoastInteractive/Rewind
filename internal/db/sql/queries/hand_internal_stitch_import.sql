-- Queries moved out of internal/stitch/import.go.
-- The SQL text matches the previous Go statement.

-- source: inline:prepareImportOperations
-- name: ImportPrepareImportOperations :one
SELECT cues,raw FROM video_transcripts WHERE video_id=$1 AND lang=$2;
