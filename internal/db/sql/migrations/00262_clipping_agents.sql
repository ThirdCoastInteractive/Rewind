-- +goose Up
-- created_by is the owning account. Keep editorial attribution independent
-- of permissions, and do not ascribe old projects to the manual editor.
ALTER TABLE clips ADD COLUMN created_by_agent text NOT NULL DEFAULT 'unknown';
ALTER TABLE stitch_projects ADD COLUMN created_by_agent text NOT NULL DEFAULT 'unknown';
ALTER TABLE clip_exports ADD COLUMN created_by_agent text NOT NULL DEFAULT 'unknown';
ALTER TABLE stitch_jobs ADD COLUMN created_by_agent text NOT NULL DEFAULT 'unknown';
ALTER TABLE clips ALTER COLUMN created_by_agent SET DEFAULT 'manual';
ALTER TABLE stitch_projects ALTER COLUMN created_by_agent SET DEFAULT 'manual';
ALTER TABLE clip_exports ALTER COLUMN created_by_agent DROP DEFAULT;
ALTER TABLE stitch_jobs ALTER COLUMN created_by_agent DROP DEFAULT;

-- Jobs may be enqueued asynchronously after approval or on a retry.
-- +goose StatementBegin
CREATE FUNCTION clipping_job_attribution() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NULLIF(NEW.created_by_agent, '') IS NULL THEN
        IF TG_TABLE_NAME = 'stitch_jobs' THEN
            NEW.created_by_agent := (SELECT created_by_agent FROM stitch_projects WHERE id = NEW.project_id);
        ELSE
            NEW.created_by_agent := (SELECT created_by_agent FROM clips WHERE id = NEW.clip_id);
        END IF;
        NEW.created_by_agent := COALESCE(NEW.created_by_agent, 'manual');
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER stitch_job_attribution BEFORE INSERT ON stitch_jobs
    FOR EACH ROW EXECUTE FUNCTION clipping_job_attribution();
CREATE TRIGGER clip_export_attribution BEFORE INSERT ON clip_exports
    FOR EACH ROW EXECUTE FUNCTION clipping_job_attribution();

CREATE TABLE clip_range_claims (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    video_id uuid NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    start_seconds double precision NOT NULL CHECK(start_seconds >= 0),
    end_seconds double precision NOT NULL CHECK(end_seconds > start_seconds AND end_seconds < 'Infinity'::float8),
    owner text NOT NULL CHECK(length(btrim(owner)) BETWEEN 1 AND 80),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL CHECK(expires_at > created_at)
);
CREATE INDEX clip_range_claims_active ON clip_range_claims(video_id, expires_at);

-- +goose Down
DROP TABLE clip_range_claims;
DROP TRIGGER clip_export_attribution ON clip_exports;
DROP TRIGGER stitch_job_attribution ON stitch_jobs;
DROP FUNCTION clipping_job_attribution();
ALTER TABLE stitch_jobs DROP COLUMN created_by_agent;
ALTER TABLE clip_exports DROP COLUMN created_by_agent;
ALTER TABLE stitch_projects DROP COLUMN created_by_agent;
ALTER TABLE clips DROP COLUMN created_by_agent;
