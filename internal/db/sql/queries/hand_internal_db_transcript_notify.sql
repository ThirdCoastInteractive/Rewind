-- Queries moved out of internal/db/transcript_notify.go.
-- The SQL text matches the previous Go statement.

-- source: notifyVideoTranscriptSQL
-- name: NotifyVideoTranscript :one
SELECT pg_notify('video_transcripts', $1);
