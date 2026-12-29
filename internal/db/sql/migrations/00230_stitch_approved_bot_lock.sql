-- +goose Up
-- Review behavior from 00225 stays. A bot also cannot change the cut, title,
-- packaging, or cover of a project that is still approved at its upload
-- revision. A person does not set rewind.actor, so a person's edit still clears
-- approval. youtube_video_id is not in the protected column list: confirming an
-- upload writes that column.

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_review_protect_project() RETURNS trigger LANGUAGE plpgsql AS $$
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
    IF current_setting('rewind.actor', true) = 'bot'
       AND OLD.review_status = 'upload'
       AND OLD.revision IS NOT DISTINCT FROM OLD.upload_ready_revision THEN
        IF TG_OP = 'DELETE' THEN
            RAISE EXCEPTION 'This project is approved. Ask for changes with return_stitch_to_review.' USING ERRCODE = 'check_violation', CONSTRAINT = 'stitch_approved_locked';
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
            RAISE EXCEPTION 'This project is approved. Ask for changes with return_stitch_to_review.' USING ERRCODE = 'check_violation', CONSTRAINT = 'stitch_approved_locked';
        END IF;
    END IF;
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_review_protect_thumbnail() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE project uuid;
DECLARE status text;
DECLARE rev bigint;
DECLARE ready bigint;
BEGIN
    project := CASE WHEN TG_OP = 'DELETE' THEN OLD.project_id ELSE NEW.project_id END;
    IF TG_OP = 'UPDATE' AND OLD.project_id IS DISTINCT FROM NEW.project_id THEN
        RAISE EXCEPTION 'A thumbnail cannot be moved to another project.' USING ERRCODE = 'check_violation';
    END IF;
    SELECT review_status, revision, upload_ready_revision
      INTO status, rev, ready
      FROM stitch_projects WHERE id = project FOR UPDATE;
    IF status = 'review' THEN
        RAISE EXCEPTION 'Project is in review. Return it to working before editing.' USING ERRCODE = 'check_violation', CONSTRAINT = 'stitch_review_locked';
    END IF;
    IF current_setting('rewind.actor', true) = 'bot'
       AND status = 'upload'
       AND rev IS NOT DISTINCT FROM ready THEN
        RAISE EXCEPTION 'This project is approved. Ask for changes with return_stitch_to_review.' USING ERRCODE = 'check_violation', CONSTRAINT = 'stitch_approved_locked';
    END IF;
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_review_protect_project() RETURNS trigger LANGUAGE plpgsql AS $$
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stitch_review_protect_thumbnail() RETURNS trigger LANGUAGE plpgsql AS $$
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
