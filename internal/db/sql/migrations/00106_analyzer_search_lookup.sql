-- +goose Up

-- Layered creator search. Groups are OR, layers inside a group are AND,
-- exclude layers are NOT. The statement is fixed; the function binds the
-- layers. GET pages do not call this. Search does, with a 2001-row cap.
--
-- Spoken and chat predicates are correlated scalar lookups. A plain EXISTS
-- is rewritten as a hash semi join and seq-scans every transcript tsvector,
-- which passes the 3s statement timeout on a common word.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION analyzer_search(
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
LANGUAGE plpgsql
STABLE
AS $$
DECLARE
    n int;
    i int;
    g int;
    grp_ids int[];
    and_sql text;
    or_sql text := '';
    whens text := '';
    expr text;
    q text;
    sc text;
    stmt text;
BEGIN
    IF p_channels IS NULL OR cardinality(p_channels) = 0 THEN
        RETURN;
    END IF;
    n := COALESCE(cardinality(p_queries), 0);
    IF n = 0
       OR cardinality(p_groups) IS DISTINCT FROM n
       OR cardinality(p_scopes) IS DISTINCT FROM n
       OR cardinality(p_excludes) IS DISTINCT FROM n THEN
        RETURN;
    END IF;

    SELECT COALESCE(array_agg(DISTINCT p_groups[s] ORDER BY p_groups[s]), ARRAY[]::int[])
      INTO grp_ids
      FROM generate_series(1, n) AS s
     WHERE NOT COALESCE(p_excludes[s], false)
       AND btrim(COALESCE(p_queries[s], '')) <> '';

    IF grp_ids IS NULL OR cardinality(grp_ids) = 0 THEN
        RETURN;
    END IF;

    FOREACH g IN ARRAY grp_ids LOOP
        and_sql := '';
        FOR i IN 1..n LOOP
            IF p_groups[i] IS DISTINCT FROM g THEN
                CONTINUE;
            END IF;
            IF btrim(COALESCE(p_queries[i], '')) = '' THEN
                CONTINUE;
            END IF;
            sc := lower(btrim(p_scopes[i]));
            q := btrim(p_queries[i]);
            expr := CASE sc
                WHEN 'spoken' THEN format(
                    'COALESCE((SELECT true FROM video_transcripts t WHERE t.video_id = v.id AND t.search @@ websearch_to_tsquery(''simple'', %L) LIMIT 1), false)', q)
                WHEN 'chat' THEN format(
                    'COALESCE((SELECT true FROM video_comments c WHERE c.video_id = v.id AND c.source = ''youtube.com/live_chat'' AND c.search @@ websearch_to_tsquery(''simple'', %L) LIMIT 1), false)', q)
                WHEN 'title' THEN format(
                    'to_tsvector(''simple'', coalesce(v.title, '''')) @@ websearch_to_tsquery(''simple'', %L)', q)
                WHEN 'description' THEN format(
                    'to_tsvector(''simple'', coalesce(v.description, '''')) @@ websearch_to_tsquery(''simple'', %L)', q)
                WHEN 'tags' THEN format(
                    'to_tsvector(''simple'', coalesce(array_to_string(v.tags, '' ''), '''')) @@ websearch_to_tsquery(''simple'', %L)', q)
                ELSE 'FALSE'
            END;
            IF COALESCE(p_excludes[i], false) THEN
                expr := 'NOT (' || expr || ')';
            ELSE
                whens := whens || format(' WHEN %s THEN %L', expr, sc);
            END IF;
            IF and_sql = '' THEN
                and_sql := expr;
            ELSE
                and_sql := and_sql || ' AND ' || expr;
            END IF;
        END LOOP;
        IF and_sql = '' THEN
            CONTINUE;
        END IF;
        IF or_sql = '' THEN
            or_sql := '(' || and_sql || ')';
        ELSE
            or_sql := or_sql || ' OR (' || and_sql || ')';
        END IF;
    END LOOP;

    IF or_sql = '' THEN
        RETURN;
    END IF;

    stmt := 'SELECT v.id, COALESCE(v.title, ''''), COALESCE(v.format, ''''), COALESCE(v.media, ''''), COALESCE(v.src, ''''), v.upload_date, CASE '
        || whens || ' ELSE '''' END'
        || ' FROM videos v'
        || ' WHERE v.channel_row_id = ANY ($1) AND (' || or_sql || ')'
        || ' AND ($2::date IS NULL OR v.upload_date >= $2::date)'
        || ' AND ($3::date IS NULL OR v.upload_date <= $3::date)'
        || ' AND (cardinality(COALESCE($4::text[], ''{}'')) = 0 OR v.format = ANY (COALESCE($4::text[], ''{}'')))'
        || ' AND (cardinality(COALESCE($5::text[], ''{}'')) = 0 OR v.availability = ANY (COALESCE($5::text[], ''{}'')))'
        || ' ORDER BY v.upload_date DESC NULLS LAST, v.id LIMIT 2001';

    RETURN QUERY EXECUTE stmt USING p_channels, p_from, p_to, p_formats, p_availability;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- Restore the 00104 body.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION analyzer_search(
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
LANGUAGE plpgsql
STABLE
AS $$
DECLARE
    n int;
    i int;
    g int;
    grp_ids int[];
    and_sql text;
    or_sql text := '';
    whens text := '';
    expr text;
    q text;
    sc text;
    stmt text;
BEGIN
    IF p_channels IS NULL OR cardinality(p_channels) = 0 THEN
        RETURN;
    END IF;
    n := COALESCE(cardinality(p_queries), 0);
    IF n = 0
       OR cardinality(p_groups) IS DISTINCT FROM n
       OR cardinality(p_scopes) IS DISTINCT FROM n
       OR cardinality(p_excludes) IS DISTINCT FROM n THEN
        RETURN;
    END IF;

    SELECT COALESCE(array_agg(DISTINCT p_groups[s] ORDER BY p_groups[s]), ARRAY[]::int[])
      INTO grp_ids
      FROM generate_series(1, n) AS s
     WHERE NOT COALESCE(p_excludes[s], false)
       AND btrim(COALESCE(p_queries[s], '')) <> '';

    IF grp_ids IS NULL OR cardinality(grp_ids) = 0 THEN
        RETURN;
    END IF;

    FOREACH g IN ARRAY grp_ids LOOP
        and_sql := '';
        FOR i IN 1..n LOOP
            IF p_groups[i] IS DISTINCT FROM g THEN
                CONTINUE;
            END IF;
            IF btrim(COALESCE(p_queries[i], '')) = '' THEN
                CONTINUE;
            END IF;
            sc := lower(btrim(p_scopes[i]));
            q := btrim(p_queries[i]);
            expr := CASE sc
                WHEN 'spoken' THEN format(
                    'EXISTS (SELECT 1 FROM video_transcripts t WHERE t.video_id = v.id AND t.search @@ websearch_to_tsquery(''simple'', %L))', q)
                WHEN 'chat' THEN format(
                    'EXISTS (SELECT 1 FROM video_comments c WHERE c.video_id = v.id AND c.source = ''youtube.com/live_chat'' AND c.search @@ websearch_to_tsquery(''simple'', %L))', q)
                WHEN 'title' THEN format(
                    'to_tsvector(''simple'', coalesce(v.title, '''')) @@ websearch_to_tsquery(''simple'', %L)', q)
                WHEN 'description' THEN format(
                    'to_tsvector(''simple'', coalesce(v.description, '''')) @@ websearch_to_tsquery(''simple'', %L)', q)
                WHEN 'tags' THEN format(
                    'to_tsvector(''simple'', coalesce(array_to_string(v.tags, '' ''), '''')) @@ websearch_to_tsquery(''simple'', %L)', q)
                ELSE 'FALSE'
            END;
            IF COALESCE(p_excludes[i], false) THEN
                expr := 'NOT (' || expr || ')';
            ELSE
                whens := whens || format(' WHEN %s THEN %L', expr, sc);
            END IF;
            IF and_sql = '' THEN
                and_sql := expr;
            ELSE
                and_sql := and_sql || ' AND ' || expr;
            END IF;
        END LOOP;
        IF and_sql = '' THEN
            CONTINUE;
        END IF;
        IF or_sql = '' THEN
            or_sql := '(' || and_sql || ')';
        ELSE
            or_sql := or_sql || ' OR (' || and_sql || ')';
        END IF;
    END LOOP;

    IF or_sql = '' THEN
        RETURN;
    END IF;

    stmt := 'SELECT v.id, COALESCE(v.title, ''''), COALESCE(v.format, ''''), COALESCE(v.media, ''''), COALESCE(v.src, ''''), v.upload_date, CASE '
        || whens || ' ELSE '''' END'
        || ' FROM videos v'
        || ' WHERE v.channel_row_id = ANY ($1) AND (' || or_sql || ')'
        || ' AND ($2::date IS NULL OR v.upload_date >= $2::date)'
        || ' AND ($3::date IS NULL OR v.upload_date <= $3::date)'
        || ' AND (cardinality(COALESCE($4::text[], ''{}'')) = 0 OR v.format = ANY (COALESCE($4::text[], ''{}'')))'
        || ' AND (cardinality(COALESCE($5::text[], ''{}'')) = 0 OR v.availability = ANY (COALESCE($5::text[], ''{}'')))'
        || ' ORDER BY v.upload_date DESC NULLS LAST, v.id LIMIT 2001';

    RETURN QUERY EXECUTE stmt USING p_channels, p_from, p_to, p_formats, p_availability;
END;
$$;
-- +goose StatementEnd
