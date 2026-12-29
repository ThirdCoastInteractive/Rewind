-- Catalog objects sqlc cannot see in the goose migrations.
-- This file is analysis-only. It is not a migration.

CREATE TABLE pg_trigger (
    tgrelid oid,
    tgname text,
    tgisinternal boolean,
    tgenabled text
);

CREATE TABLE pg_stat_activity (
    state text
);

CREATE TABLE pg_extension (
    extname text
);

CREATE TABLE pg_stat_statements_info (
    stats_reset timestamptz
);

CREATE FUNCTION pg_stat_statements_reset() RETURNS void
LANGUAGE sql AS $$ SELECT NULL::void $$;

-- The migration function body is dynamic SQL. Give sqlc a typed signature.
DROP FUNCTION IF EXISTS analyzer_search(uuid[], integer[], text[], text[], boolean[], date, date, text[], text[]);
CREATE FUNCTION analyzer_search(
    p_channels uuid[],
    p_groups integer[],
    p_scopes text[],
    p_queries text[],
    p_excludes boolean[],
    p_from date,
    p_to date,
    p_formats text[],
    p_availability text[]
) RETURNS TABLE (
    id uuid,
    title text,
    format text,
    media text,
    src text,
    upload_date date,
    scope text
)
LANGUAGE sql
STABLE
AS $$
    SELECT NULL::uuid, NULL::text, NULL::text, NULL::text, NULL::text, NULL::date, NULL::text
    WHERE false;
$$;

CREATE TABLE pg_constraint (
    contype text,
    conrelid oid,
    confrelid oid,
    conkey int2[]
);

CREATE TABLE pg_class (
    oid oid,
    relname text
);

CREATE TABLE pg_attribute (
    attrelid oid,
    attname text,
    attnum int2
);

-- The migration body branches in PL/pgSQL. sqlc only needs the signature.
DROP FUNCTION IF EXISTS catalog_comment_video_ids(tsquery, text);
CREATE FUNCTION catalog_comment_video_ids(q tsquery, qtext text)
RETURNS TABLE (video_id uuid)
LANGUAGE sql
STABLE
AS $$
    SELECT NULL::uuid WHERE false;
$$;

DROP FUNCTION IF EXISTS catalog_transcript_video_ids(tsquery);
CREATE FUNCTION catalog_transcript_video_ids(q tsquery)
RETURNS TABLE (video_id uuid)
LANGUAGE sql
STABLE
AS $$
    SELECT NULL::uuid WHERE false;
$$;

-- The migration body uses multiranges. sqlc only needs the signature.
DROP FUNCTION IF EXISTS stitch_footage_overlap(uuid);
CREATE FUNCTION stitch_footage_overlap(target uuid)
RETURNS TABLE (
    project_id uuid,
    overlap_us bigint,
    project_us bigint,
    fraction float8,
    video_id uuid,
    video_title text
)
LANGUAGE sql
STABLE
AS $$
    SELECT NULL::uuid, NULL::bigint, NULL::bigint, NULL::float8, NULL::uuid, NULL::text
    WHERE false;
$$;
