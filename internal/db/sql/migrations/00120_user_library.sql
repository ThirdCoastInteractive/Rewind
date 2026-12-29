-- +goose Up
CREATE TABLE user_videos (
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    video_id uuid NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    saved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    removed_at timestamptz,
    PRIMARY KEY (user_id, video_id)
);
CREATE INDEX user_videos_active ON user_videos(user_id, video_id) WHERE removed_at IS NULL;

-- Retained intent covers reused jobs, late playlist children and ingest retries.
CREATE TABLE user_download_requests (
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    download_job_id uuid NOT NULL REFERENCES download_jobs(id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    requested_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (user_id, download_job_id)
);

-- Backfill provenance once, never from subsequent repair activity.
INSERT INTO user_videos(user_id, video_id, saved_at)
SELECT v.archived_by, v.id, v.created_at FROM videos v JOIN users u ON u.id=v.archived_by
WHERE v.media <> 'metadata' ON CONFLICT DO NOTHING;

-- +goose StatementBegin
CREATE FUNCTION attach_user_download_request() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE linked_video uuid;
BEGIN
    -- Serialize intent insertion against child creation/video attachment.
    SELECT v.id INTO linked_video FROM download_jobs dj JOIN videos v ON v.id=dj.video_id
    WHERE dj.id=NEW.download_job_id AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000')=NEW.tenant_id;
    IF linked_video IS NOT NULL THEN
        INSERT INTO user_videos(user_id,video_id,saved_at)
        VALUES(NEW.user_id,linked_video,NEW.requested_at)
        ON CONFLICT(user_id,video_id) DO UPDATE SET saved_at=EXCLUDED.saved_at,removed_at=NULL
        WHERE user_videos.removed_at IS NOT NULL AND EXCLUDED.saved_at > user_videos.removed_at;
    END IF;
    INSERT INTO user_download_requests(user_id,download_job_id,requested_at,tenant_id)
    SELECT NEW.user_id,id,NEW.requested_at,NEW.tenant_id FROM download_jobs WHERE parent_job_id=NEW.download_job_id
    ON CONFLICT(user_id,download_job_id) DO UPDATE SET requested_at=EXCLUDED.requested_at,tenant_id=EXCLUDED.tenant_id
    WHERE EXCLUDED.requested_at > user_download_requests.requested_at;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER attach_user_download_request AFTER INSERT OR UPDATE ON user_download_requests
FOR EACH ROW EXECUTE FUNCTION attach_user_download_request();

-- +goose StatementBegin
CREATE FUNCTION attach_download_job_library() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.parent_job_id IS NOT NULL THEN
        INSERT INTO user_download_requests(user_id,download_job_id,requested_at,tenant_id)
        SELECT user_id,NEW.id,requested_at,tenant_id FROM user_download_requests WHERE download_job_id=NEW.parent_job_id
        ON CONFLICT DO NOTHING;
    END IF;
    IF NEW.video_id IS NOT NULL THEN
        INSERT INTO user_videos(user_id,video_id,saved_at)
        SELECT r.user_id,NEW.video_id,r.requested_at FROM user_download_requests r JOIN videos v ON v.id=NEW.video_id
        WHERE r.download_job_id=NEW.id AND r.tenant_id=COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000')
        ON CONFLICT(user_id,video_id) DO UPDATE SET saved_at=EXCLUDED.saved_at,removed_at=NULL
        WHERE user_videos.removed_at IS NOT NULL AND EXCLUDED.saved_at > user_videos.removed_at;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER attach_download_job_library AFTER INSERT OR UPDATE OF video_id,parent_job_id ON download_jobs
FOR EACH ROW EXECUTE FUNCTION attach_download_job_library();

-- Lock a parent before creating its child, avoiding a parent/child lock cycle.
-- +goose StatementBegin
CREATE FUNCTION lock_library_parent() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.parent_job_id IS NOT NULL THEN
        PERFORM id FROM download_jobs WHERE id=NEW.parent_job_id FOR UPDATE;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER lock_library_parent BEFORE INSERT OR UPDATE OF parent_job_id ON download_jobs
FOR EACH ROW EXECUTE FUNCTION lock_library_parent();

-- Upload/follow first provenance is explicit; updates/repairs never enroll.
-- +goose StatementBegin
CREATE FUNCTION save_initial_video_archiver() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.media <> 'metadata' THEN
        INSERT INTO user_videos(user_id,video_id)
        SELECT id,NEW.id FROM users WHERE id=NEW.archived_by ON CONFLICT DO NOTHING;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER save_initial_video_archiver AFTER INSERT ON videos
FOR EACH ROW EXECUTE FUNCTION save_initial_video_archiver();

-- +goose Down
DROP TRIGGER save_initial_video_archiver ON videos;
DROP FUNCTION save_initial_video_archiver();
DROP TRIGGER lock_library_parent ON download_jobs;
DROP FUNCTION lock_library_parent();
DROP TRIGGER attach_download_job_library ON download_jobs;
DROP FUNCTION attach_download_job_library();
DROP TRIGGER attach_user_download_request ON user_download_requests;
DROP FUNCTION attach_user_download_request();
DROP TABLE user_download_requests;
DROP TABLE user_videos;
