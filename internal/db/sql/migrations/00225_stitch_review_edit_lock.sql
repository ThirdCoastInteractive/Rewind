-- +goose Up
-- Review metadata remains writable; changes to the cut and its packaging do
-- not. The row lock taken by UPDATE makes submission and editing serialize.
-- +goose StatementBegin
CREATE FUNCTION stitch_review_protect_project() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.review_status = 'review' THEN
        IF TG_OP = 'DELETE' THEN
            RAISE EXCEPTION 'Project is in review. Return it to working before editing.' USING ERRCODE = 'check_violation', CONSTRAINT = 'stitch_review_locked';
        END IF;
        IF ROW(NEW.title, NEW.format, NEW.quality, NEW.segments, NEW.global_filters,
               NEW.document, NEW.revision, NEW.description, NEW.tags,
               NEW.youtube_chapters, NEW.youtube_playlist, NEW.variants,
               NEW.thumbnail_id, NEW.thumbnail_path)
           IS DISTINCT FROM
           ROW(OLD.title, OLD.format, OLD.quality, OLD.segments, OLD.global_filters,
               OLD.document, OLD.revision, OLD.description, OLD.tags,
               OLD.youtube_chapters, OLD.youtube_playlist, OLD.variants,
               OLD.thumbnail_id, OLD.thumbnail_path) THEN
            RAISE EXCEPTION 'Project is in review. Return it to working before editing.' USING ERRCODE = 'check_violation', CONSTRAINT = 'stitch_review_locked';
        END IF;
    END IF;
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER stitch_review_protect_project
BEFORE UPDATE OF title, format, quality, segments, global_filters, document,
    revision, description, tags, youtube_chapters, youtube_playlist, variants,
    thumbnail_id, thumbnail_path ON stitch_projects
FOR EACH ROW EXECUTE FUNCTION stitch_review_protect_project();
CREATE TRIGGER stitch_review_protect_project_delete
BEFORE DELETE ON stitch_projects
FOR EACH ROW EXECUTE FUNCTION stitch_review_protect_project();

-- Thumbnail writes serialize with the project review transition. This also
-- stops an in-flight render from replacing the cover after submission.
-- +goose StatementBegin
CREATE FUNCTION stitch_review_protect_thumbnail() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE project uuid;
DECLARE status text;
BEGIN
    project := CASE WHEN TG_OP = 'DELETE' THEN OLD.project_id ELSE NEW.project_id END;
    IF TG_OP = 'UPDATE' AND OLD.project_id IS DISTINCT FROM NEW.project_id THEN
        RAISE EXCEPTION 'A thumbnail cannot be moved to another project.' USING ERRCODE = 'check_violation';
    END IF;
    SELECT review_status INTO status FROM stitch_projects WHERE id = project FOR UPDATE;
    IF status = 'review' THEN
        RAISE EXCEPTION 'Project is in review. Return it to working before editing.' USING ERRCODE = 'check_violation', CONSTRAINT = 'stitch_review_locked';
    END IF;
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER stitch_review_protect_thumbnail
BEFORE INSERT OR UPDATE OR DELETE ON stitch_thumbnails
FOR EACH ROW EXECUTE FUNCTION stitch_review_protect_thumbnail();

-- +goose Down
DROP TRIGGER IF EXISTS stitch_review_protect_thumbnail ON stitch_thumbnails;
DROP FUNCTION IF EXISTS stitch_review_protect_thumbnail();
DROP TRIGGER IF EXISTS stitch_review_protect_project_delete ON stitch_projects;
DROP TRIGGER IF EXISTS stitch_review_protect_project ON stitch_projects;
DROP FUNCTION IF EXISTS stitch_review_protect_project();
