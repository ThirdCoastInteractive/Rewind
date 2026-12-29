-- +goose NO TRANSACTION
-- +goose Up
-- The storage guard rejects writes against purging sources. Keep those
-- and soft-deleted videos out of the limited candidate set entirely.
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_live_face_candidates_idx
    ON videos(channel_row_id, id) INCLUDE (created_at)
    WHERE media = 'file' AND duration_seconds > 0
      AND deleted_at IS NULL AND storage_purge_claimed_at IS NULL;
DROP INDEX CONCURRENTLY IF EXISTS videos_face_candidates_idx;

-- +goose Down
CREATE INDEX CONCURRENTLY IF NOT EXISTS videos_face_candidates_idx
    ON videos(channel_row_id, id) INCLUDE (created_at)
    WHERE media = 'file' AND duration_seconds > 0;
DROP INDEX CONCURRENTLY IF EXISTS videos_live_face_candidates_idx;
