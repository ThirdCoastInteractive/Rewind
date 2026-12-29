-- +goose Up
ALTER TABLE youtube_uploads
    DROP CONSTRAINT youtube_uploads_status_check,
    ADD CONSTRAINT youtube_uploads_status_check CHECK (status IN ('uploading', 'unknown', 'uploaded', 'failed', 'deleted'));

ALTER TABLE youtube_uploads ADD COLUMN deleted_at TIMESTAMPTZ;
ALTER TABLE youtube_uploads
    ADD CONSTRAINT youtube_uploads_deleted_at_check CHECK (status <> 'deleted' OR deleted_at IS NOT NULL);

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM youtube_uploads WHERE status = 'deleted') THEN
        RAISE EXCEPTION 'cannot roll back YouTube deletion tracking while deleted upload rows exist';
    END IF;
END;
$$;
-- +goose StatementEnd
ALTER TABLE youtube_uploads DROP CONSTRAINT IF EXISTS youtube_uploads_deleted_at_check;
ALTER TABLE youtube_uploads DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE youtube_uploads
    DROP CONSTRAINT IF EXISTS youtube_uploads_status_check,
    ADD CONSTRAINT youtube_uploads_status_check CHECK (status IN ('uploading', 'unknown', 'uploaded', 'failed'));
