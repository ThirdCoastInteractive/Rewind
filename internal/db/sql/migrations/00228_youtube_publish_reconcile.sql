-- +goose Up
-- A person authorizes one more attempt after an upload may already be on YouTube.
-- The open authorization is the authorized_at stamp with no consumed_at.
-- Consuming it is the claim that starts that one attempt.
ALTER TABLE youtube_uploads
    ADD COLUMN reconcile_authorized_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN reconcile_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN reconcile_authorized_at TIMESTAMPTZ,
    ADD COLUMN reconcile_consumed_at TIMESTAMPTZ;

ALTER TABLE youtube_uploads
    ADD CONSTRAINT youtube_uploads_reconcile_reason_len
    CHECK (char_length(reconcile_reason) <= 4000);

-- An uploaded id belongs on the project too. A blank project is the republish hole.
UPDATE stitch_projects AS project
SET youtube_video_id = uploaded.youtube_video_id,
    updated_at = NOW()
FROM (
    SELECT DISTINCT ON (project_id) project_id, youtube_video_id
    FROM youtube_uploads
    WHERE status = 'uploaded'
      AND project_id IS NOT NULL
      AND btrim(youtube_video_id) <> ''
    ORDER BY project_id, uploaded_at DESC NULLS LAST, export_id DESC
) AS uploaded
WHERE project.id = uploaded.project_id
  AND COALESCE(btrim(project.youtube_video_id), '') = '';

-- +goose Down
ALTER TABLE youtube_uploads DROP CONSTRAINT IF EXISTS youtube_uploads_reconcile_reason_len;
ALTER TABLE youtube_uploads
    DROP COLUMN IF EXISTS reconcile_consumed_at,
    DROP COLUMN IF EXISTS reconcile_authorized_at,
    DROP COLUMN IF EXISTS reconcile_reason,
    DROP COLUMN IF EXISTS reconcile_authorized_by;
