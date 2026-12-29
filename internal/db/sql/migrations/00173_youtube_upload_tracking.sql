-- +goose Up
CREATE TABLE youtube_uploads (
    export_kind TEXT NOT NULL CHECK (export_kind IN ('clip', 'stitch')),
    export_id UUID NOT NULL,
    project_id UUID,
    status TEXT NOT NULL CHECK (status IN ('uploading', 'unknown', 'uploaded', 'failed')),
    youtube_video_id TEXT NOT NULL DEFAULT '',
    privacy TEXT NOT NULL DEFAULT 'private' CHECK (privacy IN ('private', 'unlisted')),
    scheduled_publish_at TIMESTAMPTZ,
    uploaded_at TIMESTAMPTZ,
    processing_status TEXT NOT NULL DEFAULT '',
    file_deleted_at TIMESTAMPTZ,
    file_size_bytes BIGINT NOT NULL,
    file_modified_at_ns BIGINT NOT NULL,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (export_kind, export_id),
    CHECK (status <> 'uploaded' OR youtube_video_id <> ''),
    CHECK (file_size_bytes > 0),
    CHECK (status <> 'uploaded' OR (uploaded_at IS NOT NULL AND processing_status IN ('processing', 'succeeded'))),
    CHECK (scheduled_publish_at IS NULL OR privacy = 'private')
);

CREATE INDEX youtube_uploads_project_idx ON youtube_uploads(project_id, uploaded_at DESC)
    WHERE status = 'uploaded';

-- +goose StatementBegin
CREATE FUNCTION notify_youtube_uploads_changed() RETURNS trigger AS $$
BEGIN
    PERFORM pg_notify('youtube_uploads_changed', json_build_object(
        'export_kind', NEW.export_kind,
        'export_id', NEW.export_id,
        'project_id', NEW.project_id
    )::text);
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER youtube_uploads_changed
AFTER INSERT OR UPDATE ON youtube_uploads
FOR EACH ROW EXECUTE FUNCTION notify_youtube_uploads_changed();

-- +goose Down
DROP TRIGGER IF EXISTS youtube_uploads_changed ON youtube_uploads;
DROP FUNCTION IF EXISTS notify_youtube_uploads_changed();
DROP TABLE IF EXISTS youtube_uploads;
