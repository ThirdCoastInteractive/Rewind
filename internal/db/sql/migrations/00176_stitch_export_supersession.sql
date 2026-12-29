-- +goose Up
ALTER TABLE stitch_jobs
    ADD COLUMN output_settings_hash text,
    ADD COLUMN superseded_at timestamptz,
    ADD COLUMN superseded_by uuid REFERENCES stitch_jobs(id) ON DELETE SET NULL,
    ADD COLUMN file_deleted_at timestamptz,
    ADD COLUMN retention_reason text NOT NULL DEFAULT '';

CREATE INDEX idx_stitch_jobs_output_settings
    ON stitch_jobs(project_id, output_settings_hash, project_revision DESC, created_at DESC)
    WHERE status = 'ready' AND output_settings_hash IS NOT NULL;

CREATE INDEX idx_stitch_jobs_superseded_cleanup
    ON stitch_jobs(updated_at, id)
    WHERE status = 'ready' AND superseded_at IS NOT NULL AND file_deleted_at IS NULL AND file_path <> '';

-- +goose StatementBegin
CREATE FUNCTION notify_stitch_export_supersession() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.superseded_at IS DISTINCT FROM NEW.superseded_at
       OR OLD.file_deleted_at IS DISTINCT FROM NEW.file_deleted_at
       OR OLD.retention_reason IS DISTINCT FROM NEW.retention_reason THEN
        PERFORM pg_notify('stitch_jobs_changed', NEW.id::text);
        PERFORM pg_notify('stitch_projects_changed', NEW.project_id::text);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER stitch_export_supersession_notify
    AFTER UPDATE OF superseded_at, file_deleted_at, retention_reason ON stitch_jobs
    FOR EACH ROW EXECUTE FUNCTION notify_stitch_export_supersession();

-- +goose Down
DROP TRIGGER IF EXISTS stitch_export_supersession_notify ON stitch_jobs;
DROP FUNCTION IF EXISTS notify_stitch_export_supersession();
DROP INDEX IF EXISTS idx_stitch_jobs_output_settings;
DROP INDEX IF EXISTS idx_stitch_jobs_superseded_cleanup;
ALTER TABLE stitch_jobs
    DROP COLUMN IF EXISTS retention_reason,
    DROP COLUMN IF EXISTS file_deleted_at,
    DROP COLUMN IF EXISTS superseded_by,
    DROP COLUMN IF EXISTS superseded_at,
    DROP COLUMN IF EXISTS output_settings_hash;
