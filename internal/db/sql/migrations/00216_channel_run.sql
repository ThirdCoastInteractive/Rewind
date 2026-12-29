-- +goose Up
-- Cover approval is separate from the cut. A timeline edit clears it. A
-- thumbnail edit clears it and sends an approved cut back to review.
ALTER TABLE stitch_projects
    ADD COLUMN thumbnail_ready_id uuid REFERENCES stitch_thumbnails(id) ON DELETE SET NULL,
    ADD COLUMN thumbnail_ready_rev integer;

-- The source video with the most picture time, ignoring bumper and end-card
-- videos and the legacy segments column.
-- +goose StatementBegin
CREATE FUNCTION stitch_primary_videos(projects uuid[])
RETURNS TABLE (project_id uuid, video_id uuid)
LANGUAGE sql STABLE AS $$
    WITH bumpers AS (
        SELECT stitch_bumper_videos() AS video_id
    ),
    spans AS (
        SELECT p.id AS project_id,
               (elem->>'video_id')::uuid AS video_id,
               COALESCE((elem->>'duration_us')::bigint, 0) AS duration_us
        FROM stitch_projects p
        CROSS JOIN LATERAL jsonb_array_elements(
            CASE
                WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments'
                ELSE '[]'::jsonb
            END
        ) AS elem
        WHERE p.id = ANY(projects)
          AND COALESCE(elem->>'type', '') IN ('', 'video', 'clip')
          AND elem->>'video_id' ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
          AND COALESCE((elem->>'duration_us')::bigint, 0) > 0
          AND NOT EXISTS (
              SELECT 1 FROM bumpers b
              WHERE b.video_id = (elem->>'video_id')::uuid
          )
    )
    SELECT DISTINCT ON (project_id) project_id, video_id
    FROM (
        SELECT project_id, video_id, SUM(duration_us) AS total_us
        FROM spans
        GROUP BY project_id, video_id
    ) AS totals
    ORDER BY project_id, total_us DESC, video_id;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION stitch_project_cover_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.revision IS DISTINCT FROM OLD.revision THEN
        NEW.thumbnail_ready_id := NULL;
        NEW.thumbnail_ready_rev := NULL;
    END IF;
    IF NEW.thumbnail_id IS DISTINCT FROM OLD.thumbnail_id THEN
        NEW.thumbnail_ready_id := NULL;
        NEW.thumbnail_ready_rev := NULL;
        IF NEW.review_status = 'upload'
           AND NEW.revision IS NOT DISTINCT FROM NEW.upload_ready_revision THEN
            NEW.review_status := 'review';
            NEW.review_marked_at := now();
        END IF;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER stitch_project_cover_guard
    BEFORE UPDATE ON stitch_projects
    FOR EACH ROW EXECUTE FUNCTION stitch_project_cover_guard();

-- +goose StatementBegin
CREATE FUNCTION stitch_thumbnail_rev_clears_cover() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE stitch_projects
    SET thumbnail_ready_id = NULL,
        thumbnail_ready_rev = NULL,
        review_status = CASE
            WHEN review_status = 'upload'
             AND revision IS NOT DISTINCT FROM upload_ready_revision THEN 'review'
            ELSE review_status
        END,
        review_marked_at = CASE
            WHEN review_status = 'upload'
             AND revision IS NOT DISTINCT FROM upload_ready_revision THEN now()
            ELSE review_marked_at
        END
    WHERE thumbnail_ready_id = NEW.id
      AND thumbnail_ready_rev IS DISTINCT FROM NEW.rev;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER stitch_thumbnail_rev_clears_cover
    AFTER UPDATE OF rev ON stitch_thumbnails
    FOR EACH ROW EXECUTE FUNCTION stitch_thumbnail_rev_clears_cover();

-- +goose Down
DROP TRIGGER IF EXISTS stitch_thumbnail_rev_clears_cover ON stitch_thumbnails;
DROP FUNCTION IF EXISTS stitch_thumbnail_rev_clears_cover();
DROP TRIGGER IF EXISTS stitch_project_cover_guard ON stitch_projects;
DROP FUNCTION IF EXISTS stitch_project_cover_guard();
DROP FUNCTION IF EXISTS stitch_primary_videos(uuid[]);
ALTER TABLE stitch_projects
    DROP COLUMN IF EXISTS thumbnail_ready_rev,
    DROP COLUMN IF EXISTS thumbnail_ready_id;
