-- +goose Up
-- Context-window labels live in the tag index. A wiki page is opened only
-- when a person writes it, or once the tag has 8 moments on 2 or more
-- channels. Archived and deleted topic slugs, and their aliases, stay
-- tombstoned so the generator does not bring the page back. Counts still move.

-- +goose StatementBegin
DO $$
DECLARE r record;
BEGIN
    FOR r IN
        SELECT con.conname, con.oid
        FROM pg_constraint con
        WHERE con.conrelid = 'topics'::regclass
          AND con.connamespace = current_schema()::regnamespace
          AND con.contype = 'c'
    LOOP
        -- Evaluate only after selecting this schema's constraints. PostgreSQL
        -- may reorder SQL predicates while another test drops its schema.
        IF pg_get_constraintdef(r.oid) ILIKE '%origin%' THEN
            EXECUTE format('ALTER TABLE topics DROP CONSTRAINT %I', r.conname);
        END IF;
    END LOOP;
END $$;
-- +goose StatementEnd

ALTER TABLE topics
    ADD CONSTRAINT topics_origin_check
    CHECK (origin IN ('wiki', 'resolver', 'stub', 'system', 'person'));

CREATE TABLE topic_tags (
    tenant_id UUID NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    slug TEXT NOT NULL,
    title TEXT NOT NULL,
    moment_count INT NOT NULL DEFAULT 0,
    channel_count INT NOT NULL DEFAULT 0,
    last_moment_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, slug)
);

CREATE TABLE topic_tombstones (
    tenant_id UUID NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    key TEXT NOT NULL,
    slug TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, key)
);
CREATE INDEX topic_tombstones_slug_idx ON topic_tombstones (tenant_id, slug);

INSERT INTO topic_tags (tenant_id, slug, title, moment_count, channel_count, last_moment_at)
SELECT t.tenant_id, t.slug, t.title,
       COALESCE(agg.moment_count, 0),
       COALESCE(agg.channel_count, 0),
       agg.last_moment_at
FROM topics t
LEFT JOIN (
    SELECT cwt.tenant_id, cwt.topic_slug,
           count(*)::int AS moment_count,
           count(DISTINCT COALESCE(v.channel_row_id::text, NULLIF(lower(btrim(v.uploader)), '')))
               FILTER (WHERE v.channel_row_id IS NOT NULL OR btrim(coalesce(v.uploader, '')) <> '')::int AS channel_count,
           max(v.upload_date::timestamptz) AS last_moment_at
    FROM context_window_topics cwt
    JOIN context_windows cw ON cw.id = cwt.window_id AND NOT cw.stale AND cw.kind = 'window'
    JOIN videos v ON v.id = cw.video_id AND v.tenant_id = cwt.tenant_id
    GROUP BY cwt.tenant_id, cwt.topic_slug
) agg ON agg.tenant_id = t.tenant_id AND agg.topic_slug = t.slug;

INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
SELECT tenant_id, slug, slug, 'archived'
FROM wiki_pages
WHERE tree = 'topic' AND status = 'archived'
ON CONFLICT (tenant_id, key) DO NOTHING;

INSERT INTO topic_tombstones (tenant_id, key, slug, reason)
SELECT a.tenant_id, a.alias_norm, a.topic_slug, 'archived'
FROM topic_aliases a
JOIN wiki_pages w
  ON w.tenant_id = a.tenant_id AND w.tree = 'topic' AND w.slug = a.topic_slug
 AND w.status = 'archived'
WHERE a.alias_norm <> ''
ON CONFLICT (tenant_id, key) DO NOTHING;

-- +goose Down
UPDATE topics SET origin = 'wiki' WHERE origin = 'person';
UPDATE topics SET origin = 'resolver' WHERE origin = 'system';
ALTER TABLE topics DROP CONSTRAINT IF EXISTS topics_origin_check;
ALTER TABLE topics
    ADD CONSTRAINT topics_origin_check
    CHECK (origin IN ('wiki', 'resolver', 'stub'));
DROP TABLE IF EXISTS topic_tombstones;
DROP TABLE IF EXISTS topic_tags;
