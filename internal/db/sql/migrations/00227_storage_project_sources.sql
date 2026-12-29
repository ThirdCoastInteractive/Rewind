-- +goose Up
-- A purge claim and a source reference serialize on the referenced video row.
-- Extract UUIDs conservatively: treating an unrelated UUID as a possible
-- source is safer than dropping an old or unfamiliar segment representation.
ALTER TABLE videos ADD COLUMN storage_purge_claimed_at timestamptz;
ALTER TABLE channels ADD COLUMN storage_purge_claimed_at timestamptz;

-- Once channel cleanup starts, neither a restore nor a new child video may
-- race with fan-out. Both operations serialize on the channel row.
-- +goose StatementBegin
CREATE FUNCTION storage_guard_claimed_channel() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.storage_purge_claimed_at IS NOT NULL AND
       ROW(NEW.protected,NEW.deleted_at,NEW.purge_after,NEW.uploader)
       IS DISTINCT FROM ROW(OLD.protected,OLD.deleted_at,OLD.purge_after,OLD.uploader) THEN
        RAISE EXCEPTION 'Channel cleanup has already started' USING ERRCODE='check_violation', CONSTRAINT='storage_channel_purge_claimed';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER storage_guard_claimed_channel BEFORE UPDATE OF protected,deleted_at,purge_after,uploader ON channels
FOR EACH ROW EXECUTE FUNCTION storage_guard_claimed_channel();
-- +goose StatementBegin
CREATE FUNCTION storage_guard_video_channel() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE claimed timestamptz;
BEGIN
    IF NEW.channel_row_id IS NULL THEN RETURN NEW; END IF;
    SELECT storage_purge_claimed_at INTO claimed FROM channels WHERE id=NEW.channel_row_id FOR SHARE;
    IF claimed IS NOT NULL THEN
        RAISE EXCEPTION 'Channel cleanup has already started' USING ERRCODE='check_violation', CONSTRAINT='storage_channel_purge_claimed';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER storage_guard_video_channel BEFORE INSERT OR UPDATE OF channel_row_id ON videos
FOR EACH ROW EXECUTE FUNCTION storage_guard_video_channel();

-- A claim freezes the video's location and protection state until its worker
-- completes. Existing workers must not silently restore or reassign it.
-- +goose StatementBegin
CREATE FUNCTION storage_guard_claimed_video() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.storage_purge_claimed_at IS NOT NULL AND
       ROW(NEW.protected,NEW.deleted_at,NEW.purge_after,NEW.channel_row_id,NEW.uploader,NEW.video_path,NEW.thumbnail_path)
       IS DISTINCT FROM
       ROW(OLD.protected,OLD.deleted_at,OLD.purge_after,OLD.channel_row_id,OLD.uploader,OLD.video_path,OLD.thumbnail_path) THEN
        RAISE EXCEPTION 'Video cleanup has already started' USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER storage_guard_claimed_video BEFORE UPDATE OF protected,deleted_at,purge_after,channel_row_id,uploader,video_path,thumbnail_path ON videos
FOR EACH ROW EXECUTE FUNCTION storage_guard_claimed_video();

-- Do not let a separate immediate-delete route bypass a scheduled purge.
-- The cleanup worker sets this transaction-local flag only at finalization.
-- +goose StatementBegin
CREATE FUNCTION storage_guard_scheduled_video_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.deleted_at IS NOT NULL AND current_setting('rewind.cleanup_worker',true) IS DISTINCT FROM 'on' THEN
        RAISE EXCEPTION 'Scheduled cleanup must finish through the storage worker' USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
    END IF;
    RETURN OLD;
END $$;
-- +goose StatementEnd
CREATE TRIGGER storage_guard_scheduled_video_delete BEFORE DELETE ON videos
FOR EACH ROW EXECUTE FUNCTION storage_guard_scheduled_video_delete();

-- Protection can also be inherited through uploader aliases. Serialize those
-- changes with claims on the same uploader, including newly created channels.
-- +goose StatementBegin
CREATE FUNCTION storage_guard_channel_protection() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.protected AND btrim(NEW.uploader)<>'' THEN
        PERFORM pg_advisory_xact_lock(hashtextextended('storage-protection:' || NEW.uploader, 0));
        IF EXISTS (SELECT 1 FROM videos v WHERE v.uploader=NEW.uploader AND v.storage_purge_claimed_at IS NOT NULL) THEN
            RAISE EXCEPTION 'A video from this uploader is being purged' USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
        END IF;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER storage_guard_channel_protection BEFORE INSERT OR UPDATE OF uploader,protected ON channels
FOR EACH ROW EXECUTE FUNCTION storage_guard_channel_protection();

CREATE TABLE storage_project_video_refs (
    project_id uuid NOT NULL REFERENCES stitch_projects(id) ON DELETE CASCADE,
    video_id uuid NOT NULL REFERENCES videos(id) ON DELETE RESTRICT,
    PRIMARY KEY (project_id, video_id)
);
CREATE INDEX storage_project_video_refs_video_idx ON storage_project_video_refs(video_id, project_id);

CREATE TABLE storage_render_video_refs (
    job_id uuid NOT NULL REFERENCES stitch_jobs(id) ON DELETE CASCADE,
    video_id uuid NOT NULL REFERENCES videos(id) ON DELETE RESTRICT,
    PRIMARY KEY(job_id, video_id)
);
CREATE INDEX storage_render_video_refs_video_idx ON storage_render_video_refs(video_id, job_id);

-- Durable per-video work survives a worker restart. File paths are kept in
-- this audit row until cleanup has finished, including when the video is gone.
CREATE TABLE storage_cleanup_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    deletion_id uuid NOT NULL REFERENCES storage_deletions(id) ON DELETE RESTRICT,
    video_id uuid NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('preparing','pending','claimed','quarantined','committed','complete','blocked','retry','cancelled','cancelled_complete')),
    media_root text NOT NULL,
    quarantine_path text NOT NULL DEFAULT '',
    files jsonb NOT NULL DEFAULT '[]'::jsonb,
    snapshot_ready boolean NOT NULL DEFAULT false,
    source_present boolean NOT NULL DEFAULT true,
    last_error text NOT NULL DEFAULT '',
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (deletion_id, video_id)
);
CREATE INDEX storage_cleanup_items_pending ON storage_cleanup_items(state, created_at, id) WHERE state <> 'complete';

-- Direct video references serialize with the short purge claim and cannot be
-- created or reactivated after it. Install one guard per actual FK column.
-- +goose StatementBegin
CREATE FUNCTION storage_guard_video_reference() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE source_id uuid;
DECLARE claimed timestamptz;
BEGIN
    source_id := NULLIF(to_jsonb(NEW)->>TG_ARGV[0], '')::uuid;
    IF source_id IS NULL THEN RETURN NEW; END IF;
    SELECT storage_purge_claimed_at INTO claimed FROM videos WHERE id=source_id FOR SHARE;
    IF claimed IS NOT NULL THEN
        RAISE EXCEPTION 'Source video % is being purged', source_id USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- Clip-dependent work (including clip exports) must obey the same claim.
-- +goose StatementBegin
CREATE FUNCTION storage_guard_clip_reference() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE clip_id uuid;
DECLARE claimed timestamptz;
BEGIN
    clip_id := NULLIF(to_jsonb(NEW)->>TG_ARGV[0], '')::uuid;
    IF clip_id IS NULL THEN RETURN NEW; END IF;
    SELECT v.storage_purge_claimed_at INTO claimed
    FROM clips c JOIN videos v ON v.id=c.video_id WHERE c.id=clip_id FOR SHARE OF v,c;
    IF claimed IS NOT NULL THEN
        RAISE EXCEPTION 'Source clip % belongs to a video being purged', clip_id USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$
DECLARE ref record;
BEGIN
    FOR ref IN
        SELECT c.oid::regclass AS child, a.attname AS col,
               'storage_guard_clip_' || substr(md5(c.oid::text || ':' || a.attnum::text),1,16) AS trigger_name
        FROM pg_constraint fk JOIN pg_class c ON c.oid=fk.conrelid
        JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum=fk.conkey[1]
        WHERE fk.contype='f' AND fk.confrelid='clips'::regclass AND cardinality(fk.conkey)=1
    LOOP
        EXECUTE format('CREATE TRIGGER %I BEFORE INSERT OR UPDATE ON %s FOR EACH ROW EXECUTE FUNCTION storage_guard_clip_reference(%L)', ref.trigger_name, ref.child, ref.col);
    END LOOP;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$
DECLARE ref record;
BEGIN
    FOR ref IN
        SELECT c.oid::regclass AS child, a.attname AS col,
               'storage_guard_video_' || substr(md5(c.oid::text || ':' || a.attnum::text),1,16) AS trigger_name
        FROM pg_constraint fk JOIN pg_class c ON c.oid=fk.conrelid
        JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum=fk.conkey[1]
        WHERE fk.contype='f' AND fk.confrelid='videos'::regclass AND cardinality(fk.conkey)=1
    LOOP
        EXECUTE format('CREATE TRIGGER %I BEFORE INSERT OR UPDATE ON %s FOR EACH ROW EXECUTE FUNCTION storage_guard_video_reference(%L)', ref.trigger_name, ref.child, ref.col);
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION storage_project_video_ids(project_document jsonb, project_segments jsonb)
RETURNS TABLE(video_id uuid) LANGUAGE sql STABLE AS $$
    WITH RECURSIVE source_ids(id) AS (
        SELECT (m)[1]::uuid
        FROM regexp_matches(COALESCE(project_document::text, '') || ' ' || COALESCE(project_segments::text, ''),
            '([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})', 'g') AS m
        UNION
        SELECT (m)[1]::uuid
        FROM source_ids s JOIN stitch_jobs j ON j.id=s.id
        CROSS JOIN LATERAL regexp_matches(COALESCE(j.document_snapshot::text, '') || ' ' || COALESCE(j.segments::text, ''),
            '([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})', 'g') AS m
    )
    SELECT v.id FROM source_ids s JOIN videos v ON v.id=s.id
    UNION
    SELECT c.video_id FROM source_ids s JOIN clips c ON c.id=s.id;
$$;
-- +goose StatementEnd

-- Validate named sources even if they vanished while a source-row lock was
-- being acquired. This prevents saving a project/render with an incomplete
-- reference set after another transaction removes its source.
-- +goose StatementBegin
CREATE FUNCTION storage_assert_sources(doc jsonb, segments jsonb) RETURNS void LANGUAGE plpgsql AS $$
DECLARE payload jsonb;
DECLARE field text;
DECLARE raw jsonb;
DECLARE value text;
DECLARE exists_source boolean;
BEGIN
    FOR payload IN
        WITH RECURSIVE ids(id) AS (
            SELECT (m)[1]::uuid FROM regexp_matches(COALESCE(doc::text,'') || ' ' || COALESCE(segments::text,''),
                '([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})', 'g') m
            UNION
            SELECT (m)[1]::uuid FROM ids i JOIN stitch_jobs j ON j.id=i.id
            CROSS JOIN LATERAL regexp_matches(COALESCE(j.document_snapshot::text,'') || ' ' || COALESCE(j.segments::text,''),
                '([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})', 'g') m
        )
        SELECT doc WHERE doc IS NOT NULL UNION ALL SELECT segments WHERE segments IS NOT NULL
        UNION ALL SELECT j.document_snapshot FROM ids i JOIN stitch_jobs j ON j.id=i.id WHERE j.document_snapshot IS NOT NULL
        UNION ALL SELECT j.segments FROM ids i JOIN stitch_jobs j ON j.id=i.id WHERE j.segments IS NOT NULL
    LOOP
        FOREACH field IN ARRAY ARRAY['video_id','source_video_id','clip_id','export_job_id','stitch_job_id'] LOOP
            FOR raw IN SELECT jsonb_path_query(payload, ('$.' || '**.' || field)::jsonpath) LOOP
                IF jsonb_typeof(raw) <> 'string' THEN CONTINUE; END IF;
                value := raw #>> '{}';
                IF value = '' THEN CONTINUE; END IF;
                IF value !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN
                    RAISE EXCEPTION 'Invalid source %: %', field, value USING ERRCODE='check_violation', CONSTRAINT='storage_source_unavailable';
                END IF;
                IF field IN ('video_id','source_video_id') THEN
                    SELECT EXISTS(SELECT 1 FROM videos WHERE id=value::uuid) INTO exists_source;
                ELSIF field='clip_id' THEN
                    SELECT EXISTS(SELECT 1 FROM clips WHERE id=value::uuid) INTO exists_source;
                ELSE
                    SELECT EXISTS(SELECT 1 FROM stitch_jobs WHERE id=value::uuid) INTO exists_source;
                END IF;
                IF NOT exists_source THEN
                    RAISE EXCEPTION 'Source % % is unavailable', field, value USING ERRCODE='check_violation', CONSTRAINT='storage_source_unavailable';
                END IF;
            END LOOP;
        END LOOP;
    END LOOP;
END $$;
-- +goose StatementEnd

-- Active renders can consume footage without an associated project.
-- +goose StatementBegin
CREATE FUNCTION storage_refresh_render_video_refs() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE source record;
BEGIN
    DELETE FROM storage_render_video_refs WHERE job_id=NEW.id;
    IF NEW.status::text NOT IN ('queued','processing') THEN RETURN NEW; END IF;
    FOR source IN
        SELECT v.id,v.storage_purge_claimed_at FROM videos v
        JOIN storage_project_video_ids(NEW.document_snapshot, NEW.segments) refs ON refs.video_id=v.id
        ORDER BY v.id FOR SHARE OF v
    LOOP
        IF source.storage_purge_claimed_at IS NOT NULL THEN
            RAISE EXCEPTION 'Source video % is being purged', source.id USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
        END IF;
        INSERT INTO storage_render_video_refs(job_id,video_id) VALUES(NEW.id,source.id);
    END LOOP;
    PERFORM storage_assert_sources(NEW.document_snapshot,NEW.segments);
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER storage_refresh_render_video_refs
AFTER INSERT OR UPDATE OF document_snapshot, segments, status ON stitch_jobs
FOR EACH ROW EXECUTE FUNCTION storage_refresh_render_video_refs();
INSERT INTO storage_render_video_refs(job_id,video_id)
SELECT j.id,refs.video_id FROM stitch_jobs j
CROSS JOIN LATERAL storage_project_video_ids(j.document_snapshot,j.segments) refs
WHERE j.status::text IN ('queued','processing');

-- +goose StatementBegin
CREATE FUNCTION storage_refresh_project_video_refs() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE source record;
DECLARE payload jsonb;
DECLARE field text;
DECLARE raw jsonb;
DECLARE value text;
DECLARE exists_source boolean;
BEGIN
    DELETE FROM storage_project_video_refs WHERE project_id=NEW.id;
    IF NEW.archived_at IS NOT NULL THEN RETURN NEW; END IF;
    FOR source IN
        SELECT v.id, v.storage_purge_claimed_at
        FROM videos v JOIN storage_project_video_ids(NEW.document, NEW.segments) refs ON refs.video_id=v.id
        ORDER BY v.id FOR SHARE OF v
    LOOP
        IF source.storage_purge_claimed_at IS NOT NULL THEN
            RAISE EXCEPTION 'Source video % is being purged', source.id USING ERRCODE='check_violation', CONSTRAINT='storage_video_purge_claimed';
        END IF;
        INSERT INTO storage_project_video_refs(project_id,video_id) VALUES(NEW.id,source.id);
    END LOOP;
    -- The video or clip could have disappeared while this transaction waited
    -- for the row lock. Never silently index an incomplete reference set.
    FOR payload IN
        WITH RECURSIVE ids(id) AS (
            SELECT (m)[1]::uuid
            FROM regexp_matches(COALESCE(NEW.document::text,'') || ' ' || COALESCE(NEW.segments::text,''),
                '([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})', 'g') m
            UNION
            SELECT (m)[1]::uuid FROM ids i JOIN stitch_jobs j ON j.id=i.id
            CROSS JOIN LATERAL regexp_matches(COALESCE(j.document_snapshot::text,'') || ' ' || COALESCE(j.segments::text,''),
                '([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})', 'g') m
        )
        SELECT NEW.document WHERE NEW.document IS NOT NULL
        UNION ALL SELECT NEW.segments WHERE NEW.segments IS NOT NULL
        UNION ALL SELECT j.document_snapshot FROM ids i JOIN stitch_jobs j ON j.id=i.id WHERE j.document_snapshot IS NOT NULL
        UNION ALL SELECT j.segments FROM ids i JOIN stitch_jobs j ON j.id=i.id WHERE j.segments IS NOT NULL
    LOOP
        FOREACH field IN ARRAY ARRAY['video_id','source_video_id','clip_id','export_job_id','stitch_job_id'] LOOP
            FOR raw IN SELECT jsonb_path_query(payload, ('$.' || '**.' || field)::jsonpath) LOOP
                IF jsonb_typeof(raw) <> 'string' THEN CONTINUE; END IF;
                value := raw #>> '{}';
                IF value = '' THEN CONTINUE; END IF;
                IF value !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN
                    RAISE EXCEPTION 'Invalid source %: %', field, value USING ERRCODE='check_violation', CONSTRAINT='storage_source_unavailable';
                END IF;
                IF field IN ('video_id','source_video_id') THEN
                    SELECT EXISTS(SELECT 1 FROM videos WHERE id=value::uuid) INTO exists_source;
                ELSIF field='clip_id' THEN
                    SELECT EXISTS(SELECT 1 FROM clips WHERE id=value::uuid) INTO exists_source;
                ELSE
                    SELECT EXISTS(SELECT 1 FROM stitch_jobs WHERE id=value::uuid) INTO exists_source;
                END IF;
                IF NOT exists_source THEN
                    RAISE EXCEPTION 'Source % % is unavailable', field, value USING ERRCODE='check_violation', CONSTRAINT='storage_source_unavailable';
                END IF;
            END LOOP;
        END LOOP;
    END LOOP;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER storage_refresh_project_video_refs
AFTER INSERT OR UPDATE OF document, segments, archived_at ON stitch_projects
FOR EACH ROW EXECUTE FUNCTION storage_refresh_project_video_refs();

-- Cold-media release is separate from deletion. It must nevertheless refuse
-- to remove footage that a project or active render currently references.
-- +goose StatementBegin
CREATE FUNCTION storage_guard_media_release() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF ((OLD.video_path IS NOT NULL AND NEW.video_path IS NULL) OR (OLD.media='file' AND NEW.media='metadata')) AND (
        EXISTS(SELECT 1 FROM storage_project_video_refs WHERE video_id=OLD.id)
        OR EXISTS(SELECT 1 FROM storage_render_video_refs WHERE video_id=OLD.id)
        OR EXISTS(SELECT 1 FROM clips WHERE video_id=OLD.id AND archived_at IS NULL)
        OR EXISTS(SELECT 1 FROM clip_exports ce JOIN clips cl ON cl.id=ce.clip_id WHERE cl.video_id=OLD.id AND ce.status::text IN ('queued','processing'))
        OR EXISTS(SELECT 1 FROM compose_jobs WHERE video_id=OLD.id AND status::text IN ('queued','processing'))
        OR EXISTS(SELECT 1 FROM voice_campaign_targets WHERE video_id=OLD.id)
        OR EXISTS(SELECT 1 FROM download_jobs WHERE video_id=OLD.id AND status::text IN ('queued','processing'))
        OR EXISTS(SELECT 1 FROM ingest_jobs WHERE video_id=OLD.id AND status::text IN ('queued','processing'))
        OR EXISTS(SELECT 1 FROM ml_jobs WHERE video_id=OLD.id AND status::text IN ('queued','processing','waiting_model','waiting_assets','retry_wait','paused'))
    ) THEN
        RAISE EXCEPTION 'Video is referenced by a project or active render' USING ERRCODE='check_violation', CONSTRAINT='storage_source_in_use';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER storage_guard_media_release BEFORE UPDATE OF video_path,media ON videos
FOR EACH ROW EXECUTE FUNCTION storage_guard_media_release();

INSERT INTO storage_project_video_refs(project_id,video_id)
SELECT p.id, refs.video_id FROM stitch_projects p
CROSS JOIN LATERAL storage_project_video_ids(p.document,p.segments) refs
WHERE p.archived_at IS NULL;

-- Source identity of an existing clip or render must not change behind the
-- reference index. Normal archival and render-status updates remain allowed.
-- +goose StatementBegin
CREATE FUNCTION storage_guard_source_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_TABLE_NAME='clips' THEN
        IF OLD.video_id IS DISTINCT FROM NEW.video_id THEN
            RAISE EXCEPTION 'Clip source cannot be changed' USING ERRCODE='check_violation';
        END IF;
    ELSE
        IF OLD.document_snapshot IS DISTINCT FROM NEW.document_snapshot OR OLD.segments IS DISTINCT FROM NEW.segments THEN
            RAISE EXCEPTION 'Export source cannot be changed' USING ERRCODE='check_violation';
        END IF;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER storage_guard_clip_source BEFORE UPDATE OF video_id ON clips
FOR EACH ROW EXECUTE FUNCTION storage_guard_source_identity();
CREATE TRIGGER storage_guard_export_source BEFORE UPDATE OF document_snapshot, segments ON stitch_jobs
FOR EACH ROW EXECUTE FUNCTION storage_guard_source_identity();

-- +goose Down
DROP TRIGGER IF EXISTS storage_guard_export_source ON stitch_jobs;
DROP TRIGGER IF EXISTS storage_guard_clip_source ON clips;
DROP FUNCTION IF EXISTS storage_guard_source_identity();
DROP TRIGGER IF EXISTS storage_refresh_project_video_refs ON stitch_projects;
DROP FUNCTION IF EXISTS storage_refresh_project_video_refs();
DROP TRIGGER IF EXISTS storage_guard_media_release ON videos;
DROP FUNCTION IF EXISTS storage_guard_media_release();
DROP TRIGGER IF EXISTS storage_refresh_render_video_refs ON stitch_jobs;
DROP FUNCTION IF EXISTS storage_refresh_render_video_refs();
DROP TABLE IF EXISTS storage_render_video_refs;
DROP FUNCTION IF EXISTS storage_assert_sources(jsonb,jsonb);
DROP FUNCTION IF EXISTS storage_project_video_ids(jsonb,jsonb);
-- +goose StatementBegin
DO $$
DECLARE trg record;
BEGIN
    FOR trg IN SELECT tgrelid::regclass AS child,tgname FROM pg_trigger
        WHERE NOT tgisinternal AND tgfoid='storage_guard_clip_reference()'::regprocedure
    LOOP EXECUTE format('DROP TRIGGER %I ON %s',trg.tgname,trg.child); END LOOP;
END $$;
-- +goose StatementEnd
DROP FUNCTION IF EXISTS storage_guard_clip_reference();
-- +goose StatementBegin
DO $$
DECLARE trg record;
BEGIN
    FOR trg IN SELECT tgrelid::regclass AS child,tgname FROM pg_trigger
        WHERE NOT tgisinternal AND tgfoid='storage_guard_video_reference()'::regprocedure
    LOOP EXECUTE format('DROP TRIGGER %I ON %s',trg.tgname,trg.child); END LOOP;
END $$;
-- +goose StatementEnd
DROP FUNCTION IF EXISTS storage_guard_video_reference();
DROP TABLE IF EXISTS storage_cleanup_items;
DROP TABLE IF EXISTS storage_project_video_refs;
DROP TRIGGER IF EXISTS storage_guard_channel_protection ON channels;
DROP FUNCTION IF EXISTS storage_guard_channel_protection();
DROP TRIGGER IF EXISTS storage_guard_claimed_video ON videos;
DROP FUNCTION IF EXISTS storage_guard_claimed_video();
DROP TRIGGER IF EXISTS storage_guard_scheduled_video_delete ON videos;
DROP FUNCTION IF EXISTS storage_guard_scheduled_video_delete();
DROP TRIGGER IF EXISTS storage_guard_video_channel ON videos;
DROP FUNCTION IF EXISTS storage_guard_video_channel();
DROP TRIGGER IF EXISTS storage_guard_claimed_channel ON channels;
DROP FUNCTION IF EXISTS storage_guard_claimed_channel();
ALTER TABLE channels DROP COLUMN IF EXISTS storage_purge_claimed_at;
ALTER TABLE videos DROP COLUMN IF EXISTS storage_purge_claimed_at;
