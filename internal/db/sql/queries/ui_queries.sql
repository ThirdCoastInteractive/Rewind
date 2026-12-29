-- ListDownloadJobsByUser returns all download jobs for a user
-- name: ListDownloadJobsByUser :many
SELECT *
FROM download_jobs
WHERE archived_by = sqlc.arg(archived_by)
  AND archived = FALSE
ORDER BY created_at DESC
LIMIT sqlc.arg(page_limit);

-- ListRecentDownloadJobs returns one recent row per normalized source URL
-- and job type. x.com and twitter.com hosts collapse to https://x.com<path>
-- with the query, fragment, and trailing slash removed (videoid.NormalizeSourceURL).
-- duplicate_count is how many unarchived rows that group contains (×N).
-- name: ListRecentDownloadJobs :many
  WITH visible_downloads AS NOT MATERIALIZED (
      -- Exclude both explicit assets and legacy synthetic parents before
      -- choosing each winner, looking for newer rows or counting duplicates.
      SELECT * FROM download_jobs
      WHERE kind <> 'assets'
        AND NOT (refresh AND attempts = 0 AND started_at IS NULL AND finished_at IS NULL
                 AND video_id IS NOT NULL AND COALESCE(btrim(spool_dir),'') = ''
                 AND COALESCE(btrim(info_json_path),'') = '')
  ), top_jobs AS (
      -- The partial created_at index walks newest active jobs and stops after
      -- finding 100 group winners. The NOT EXISTS probe uses the normalized-key
      -- index to reject jobs superseded by a newer row in the same group.
      SELECT dj.id, dj.created_at, dj.kind,
          CASE
              WHEN btrim(dj.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
              THEN 'https://x.com' || regexp_replace(
                  split_part(split_part(regexp_replace(btrim(dj.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                  '/+$', ''
              )
              ELSE btrim(dj.url)
          END AS source_key
      FROM visible_downloads dj
      WHERE dj.archived = FALSE
        AND NOT EXISTS (
            SELECT 1
            FROM visible_downloads newer
            WHERE newer.archived = FALSE
              AND newer.kind = dj.kind
              AND md5(CASE
                  WHEN btrim(newer.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
                  THEN 'https://x.com' || regexp_replace(
                      split_part(split_part(regexp_replace(btrim(newer.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                      '/+$', ''
                  )
                  ELSE btrim(newer.url)
              END) = md5(CASE
                  WHEN btrim(dj.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
                  THEN 'https://x.com' || regexp_replace(
                      split_part(split_part(regexp_replace(btrim(dj.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                      '/+$', ''
                  )
                  ELSE btrim(dj.url)
              END)
              AND (CASE
                  WHEN btrim(newer.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
                  THEN 'https://x.com' || regexp_replace(
                      split_part(split_part(regexp_replace(btrim(newer.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                      '/+$', ''
                  )
                  ELSE btrim(newer.url)
              END) = (CASE
                  WHEN btrim(dj.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
                  THEN 'https://x.com' || regexp_replace(
                      split_part(split_part(regexp_replace(btrim(dj.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                      '/+$', ''
                  )
                  ELSE btrim(dj.url)
              END)
              AND (newer.created_at, newer.id) > (dj.created_at, dj.id)
        )
      ORDER BY dj.created_at DESC, dj.id DESC
      LIMIT 100
  )
  SELECT dj.id, dj.created_at, dj.updated_at, dj.url, dj.archived_by, dj.status,
      dj.attempts, dj.last_error, dj.started_at, dj.finished_at, dj.spool_dir,
      dj.info_json_path, dj.video_id, dj.refresh, dj.process_pid, dj.archived,
      dj.extra_args, dj.kind, dj.parent_job_id, dj.batch_label, dj.batch_total,
      dj.watch_id, dj.dedupe_key, dj.finish_partial,
      (SELECT count(*)::bigint FROM visible_downloads dup
       WHERE dup.archived = FALSE AND dup.kind = top_jobs.kind
         AND md5(CASE
             WHEN btrim(dup.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
             THEN 'https://x.com' || regexp_replace(
                 split_part(split_part(regexp_replace(btrim(dup.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                 '/+$', ''
             )
             ELSE btrim(dup.url)
         END) = md5(top_jobs.source_key)
         AND (CASE
             WHEN btrim(dup.url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
             THEN 'https://x.com' || regexp_replace(
                 split_part(split_part(regexp_replace(btrim(dup.url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                 '/+$', ''
             )
             ELSE btrim(dup.url)
         END) = top_jobs.source_key) AS duplicate_count
  FROM top_jobs
  JOIN download_jobs dj ON dj.id = top_jobs.id
  ORDER BY dj.created_at DESC, dj.id DESC;

-- GetDownloadJobByID returns a download job by ID
-- name: GetDownloadJobByID :one
SELECT *
FROM download_jobs
WHERE id = sqlc.arg(id);

-- name: ListLibraryMatches :many
-- Keep full rows, clip statistics and excerpt generation out of OFFSET.
WITH params AS NOT MATERIALIZED (
    SELECT to_tsquery('simple', NULLIF(btrim(sqlc.narg('tsquery')::text), '')) AS tsq,
           NULLIF(btrim(sqlc.narg('tsquery')::text), '') AS tsq_text,
           NULLIF(btrim(sqlc.narg('query')::text), '') AS raw,
           sqlc.narg('search_in')::text AS search_in
),
field_clauses AS (
    SELECT value->>'field' AS field, value->>'text' AS phrase, row_number() OVER () AS ordinality
    FROM jsonb_array_elements(COALESCE(sqlc.narg('field_clauses')::jsonb, '[]'::jsonb))
),
field_hits AS (
    SELECT fc.ordinality, fv.id AS video_id
    FROM field_clauses fc JOIN videos fv ON to_tsvector('simple', COALESCE(fv.title, '')) @@ phraseto_tsquery('simple', fc.phrase)
    WHERE fc.field = 'title' AND fv.deleted_at IS NULL AND fv.media <> 'metadata'
      AND video_search_vector(fv.title, NULL::text, NULL::text[], fv.description) @@ plainto_tsquery('simple', fc.phrase)
    UNION ALL
    SELECT fc.ordinality, fv.id AS video_id
    FROM field_clauses fc JOIN videos fv ON fc.phrase <> '' AND strpos(lower(fv.src), lower(fc.phrase)) > 0
    WHERE fc.field = 'url' AND fv.deleted_at IS NULL AND fv.media <> 'metadata'
    UNION ALL
    SELECT fc.ordinality, fv.id AS video_id
    FROM field_clauses fc JOIN videos fv ON to_tsvector('simple', COALESCE(fv.description, '')) @@ phraseto_tsquery('simple', fc.phrase)
    WHERE fc.field = 'description' AND fv.deleted_at IS NULL AND fv.media <> 'metadata'
      AND video_search_vector(fv.title, NULL::text, NULL::text[], fv.description) @@ plainto_tsquery('simple', fc.phrase)
    UNION ALL
    SELECT fc.ordinality, fv.id AS video_id
    FROM field_clauses fc JOIN videos fv ON to_tsvector('simple', COALESCE(fv.uploader, '')) @@ phraseto_tsquery('simple', fc.phrase)
    WHERE fc.field = 'uploader' AND fv.deleted_at IS NULL AND fv.media <> 'metadata'
    UNION ALL
    SELECT fc.ordinality, ft.video_id AS video_id
    FROM field_clauses fc JOIN playable_transcripts ft ON ft.search @@ phraseto_tsquery('simple', fc.phrase)
    WHERE fc.field = 'transcript'
    UNION ALL
    SELECT fc.ordinality, fw.video_id AS video_id
    FROM field_clauses fc JOIN context_windows fw ON NOT fw.stale AND fw.search @@ phraseto_tsquery('simple', fc.phrase)
    WHERE fc.field = 'context'
),
field_matches AS (
    SELECT video_id FROM field_hits
    GROUP BY video_id
    HAVING count(DISTINCT ordinality) = (SELECT count(*) FROM field_clauses)
),
transcript_candidates AS MATERIALIZED (
    SELECT (hit.value->>0)::uuid AS video_id,(hit.value->>1)::float8 AS score,
           (hit.value->>2)::uuid AS transcript_id
    FROM jsonb_array_elements(sqlc.narg('transcript_hits')::jsonb) AS hit(value)
),
chapter_slot AS MATERIALIZED (
    SELECT t.slot FROM library_rank_terms t CROSS JOIN params p
    WHERE p.search_in='chapter' AND t.query_text=p.tsq::text
),
-- Materialize only IDs and scores. Sorting full positional vectors here
-- previously spilled the chapter ranking to disk for common prefixes.
chapter_scores AS MATERIALIZED (
    SELECT cw.video_id,cw.window_id,ts_rank_cd(cw.search,p.tsq) AS score
    FROM library_chapters cw CROSS JOIN params p
    WHERE p.search_in='chapter' AND p.tsq IS NOT NULL AND cw.search @@ p.tsq
      AND NOT EXISTS (SELECT 1 FROM chapter_slot)
    UNION ALL
    SELECT s.video_id,s.window_id,s.scores[t.slot]
    FROM chapter_slot t CROSS JOIN library_chapter_scores s
    WHERE t.slot<=24 AND s.scores[t.slot] IS NOT NULL
    UNION ALL
    SELECT h.video_id,h.window_id,h.score
    FROM library_chapter_postings h JOIN chapter_slot t ON t.slot=h.slot
    WHERE t.slot>24
),
chapter_winners AS MATERIALIZED (
    SELECT DISTINCT ON (video_id) video_id,window_id,score
    FROM chapter_scores ORDER BY video_id,score DESC,window_id
),
hits AS (
    -- Search the partial GIN index for Library and the original vector for
    -- clients that still combine all sources.
    SELECT v.id AS video_id,
        CASE WHEN p.search_in = 'library' THEN
            CASE WHEN fields.title @@ p.tsq THEN 2 + ts_rank_cd(fields.title, p.tsq, 32) ELSE 0 END
            + CASE WHEN fields.description @@ p.tsq THEN ts_rank_cd(fields.description, p.tsq, 32) ELSE 0 END
        ELSE ts_rank_cd(v.search, p.tsq) * CASE WHEN fields.title @@ p.tsq THEN 4 ELSE 1 END END AS rank,
        fields.title @@ p.tsq AS title_match,
        CASE WHEN p.search_in IS NULL THEN to_tsvector('simple', coalesce(v.uploader, '')) @@ p.tsq ELSE FALSE END AS uploader_match,
        fields.description @@ p.tsq AS description_match,
        CASE WHEN p.search_in IS NULL THEN to_tsvector('simple', coalesce(array_to_string(v.tags, ' '), '')) @@ p.tsq ELSE FALSE END AS tags_match,
        FALSE AS comment_match, FALSE AS transcript_match, FALSE AS context_window_match
    FROM videos v
    CROSS JOIN params p
    CROSS JOIN LATERAL (
        SELECT to_tsvector('simple', coalesce(v.title, '')) AS title,
               to_tsvector('simple', coalesce(v.description, '')) AS description
    ) fields
    WHERE p.tsq IS NOT NULL AND (p.search_in IS NULL OR p.search_in = 'library')
      AND CASE WHEN p.search_in = 'library'
          THEN video_search_vector(v.title, NULL::text, NULL::text[], v.description) @@ p.tsq
          ELSE v.search @@ p.tsq END
      AND (p.search_in IS NULL OR fields.title @@ p.tsq OR fields.description @@ p.tsq)
      AND v.deleted_at IS NULL AND v.media <> 'metadata'
      AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
      AND (sqlc.narg('channel_row_id')::uuid IS NULL OR v.channel_row_id = sqlc.narg('channel_row_id'))
      AND (sqlc.narg('mine_user_id')::uuid IS NULL OR EXISTS (
          SELECT 1 FROM user_videos uv
          WHERE uv.video_id = v.id AND uv.user_id = sqlc.narg('mine_user_id') AND uv.removed_at IS NULL
      ))
    UNION ALL
    -- Retain the original aggregate term matching for non-web callers.
    SELECT vc.video_id, max(ts_rank_cd(vc.search, p.tsq)) * 1.5,
        FALSE, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE
    FROM video_comments vc
    CROSS JOIN params p
    WHERE p.search_in IS NULL AND p.tsq IS NOT NULL AND vc.search @@ p.tsq
    GROUP BY vc.video_id
    UNION ALL
    -- Positive single terms and prefixes are exact on the per-video lexeme
    -- union. Multi-term or phrase queries must match within one comment.
    SELECT v.id, 1, FALSE, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE
    FROM videos v
    CROSS JOIN params p
    WHERE p.search_in = 'comments' AND p.tsq IS NOT NULL
      AND v.deleted_at IS NULL AND v.media <> 'metadata'
      AND v.comment_lexemes <> ''::tsvector
      AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
      AND (sqlc.narg('channel_row_id')::uuid IS NULL OR v.channel_row_id = sqlc.narg('channel_row_id'))
      AND (sqlc.narg('mine_user_id')::uuid IS NULL OR EXISTS (
          SELECT 1 FROM user_videos uv
          WHERE uv.video_id = v.id AND uv.user_id = sqlc.narg('mine_user_id') AND uv.removed_at IS NULL
      ))
      AND CASE
          WHEN strpos(p.tsq_text, '!') > 0 THEN TRUE
          ELSE v.comment_lexemes @@ to_tsquery('simple', replace(p.tsq_text, '<->', '&'))
      END
      AND CASE
          WHEN p.tsq_text ~ '[&<!]' THEN EXISTS (
              SELECT 1 FROM video_comments c WHERE c.video_id = v.id AND c.search @@ p.tsq
          )
          ELSE TRUE
      END
    UNION ALL
    SELECT vt.video_id, max(CASE WHEN sqlc.arg(sort_order) = 'relevance' THEN ts_rank_cd(vt.search, p.tsq) ELSE 0 END) * 3,
        FALSE, FALSE, FALSE, FALSE, FALSE, TRUE, FALSE
    FROM playable_transcripts vt
    JOIN videos v ON v.id = vt.video_id
    CROSS JOIN params p
    WHERE sqlc.narg('transcript_hits')::jsonb IS NULL
      AND p.tsq IS NOT NULL AND (p.search_in IS NULL OR p.search_in = 'transcript')
      AND vt.search @@ p.tsq
      AND v.media <> 'metadata' AND v.deleted_at IS NULL
      AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
      AND (sqlc.narg('channel_row_id')::uuid IS NULL OR v.channel_row_id = sqlc.narg('channel_row_id'))
      AND (sqlc.narg('mine_user_id')::uuid IS NULL OR EXISTS (
          SELECT 1 FROM user_videos uv
          WHERE uv.video_id = v.id AND uv.user_id = sqlc.narg('mine_user_id') AND uv.removed_at IS NULL
      ))
    GROUP BY vt.video_id
    UNION ALL
    -- Only the unfiltered transcript candidates are reusable. Apply the
    -- current tenant, membership and every other filter in the outer query.
    SELECT hit.video_id,hit.score,
        FALSE, FALSE, FALSE, FALSE, FALSE, TRUE, FALSE
    FROM transcript_candidates hit
    CROSS JOIN params p
    WHERE p.search_in = 'transcript' AND p.tsq IS NOT NULL
    UNION ALL
    SELECT video_id, score*2, FALSE,FALSE,FALSE,FALSE,FALSE,FALSE,TRUE
    FROM chapter_winners
    UNION ALL
    -- Combined-source clients also search shorts.
    SELECT cw.video_id, max(CASE WHEN sqlc.arg(sort_order) = 'relevance' THEN ts_rank_cd(cw.search, p.tsq) ELSE 0 END) * 2,
        FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, TRUE
    FROM context_windows cw
    JOIN videos v ON v.id = cw.video_id
    CROSS JOIN params p
    WHERE p.tsq IS NOT NULL AND p.search_in IS NULL
      AND NOT cw.stale AND cw.search @@ p.tsq
      AND v.media <> 'metadata' AND v.deleted_at IS NULL
      AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
      AND (sqlc.narg('channel_row_id')::uuid IS NULL OR v.channel_row_id = sqlc.narg('channel_row_id'))
      AND (sqlc.narg('mine_user_id')::uuid IS NULL OR EXISTS (
          SELECT 1 FROM user_videos uv
          WHERE uv.video_id = v.id AND uv.user_id = sqlc.narg('mine_user_id') AND uv.removed_at IS NULL
      ))
    GROUP BY cw.video_id
),
ranked AS (
    SELECT video_id, sum(rank) AS rank,
        bool_or(title_match) AS search_match_title,
        bool_or(uploader_match) AS search_match_uploader,
        bool_or(description_match) AS search_match_description,
        bool_or(tags_match) AS search_match_tags,
        bool_or(comment_match) AS search_match_comment,
        bool_or(transcript_match) AS search_match_transcript,
        bool_or(context_window_match) AS search_match_context_window
    FROM hits
    GROUP BY video_id
)

SELECT v.id, count(*) OVER() AS total_count, winner.transcript_id,chapter.window_id,
    COALESCE(r.search_match_title, FALSE) AS search_match_title,
    COALESCE(r.search_match_uploader, FALSE) AS search_match_uploader,
    COALESCE(r.search_match_description, FALSE) AS search_match_description,
    COALESCE(r.search_match_tags, FALSE) AS search_match_tags,
    COALESCE(r.search_match_comment, FALSE) AS search_match_comment,
    COALESCE(r.search_match_transcript, FALSE) AS search_match_transcript,
    COALESCE(r.search_match_context_window, FALSE) AS search_match_context_window
FROM videos v
LEFT JOIN ranked r ON r.video_id = v.id
LEFT JOIN transcript_candidates winner ON winner.video_id=v.id
LEFT JOIN chapter_winners chapter ON chapter.video_id=v.id
CROSS JOIN params p
WHERE
    v.deleted_at IS NULL
    AND
    -- Metadata-only catalog entries are not playable videos and never belong in card feeds.
    v.media <> 'metadata'
    -- Full-text / substring search (optional).
    AND (p.raw IS NULL OR r.video_id IS NOT NULL)
    AND (COALESCE(cardinality(sqlc.narg('sources')::text[]),0)=0
      OR ('title'=ANY(sqlc.narg('sources')::text[]) AND r.search_match_title)
      OR ('description'=ANY(sqlc.narg('sources')::text[]) AND r.search_match_description)
      OR ('tags'=ANY(sqlc.narg('sources')::text[]) AND r.search_match_tags)
      OR ('comments'=ANY(sqlc.narg('sources')::text[]) AND r.search_match_comment)
      OR ('transcript'=ANY(sqlc.narg('sources')::text[]) AND r.search_match_transcript)
      OR ('context_windows'=ANY(sqlc.narg('sources')::text[]) AND r.search_match_context_window)
      OR ('uploader'=ANY(sqlc.narg('sources')::text[]) AND r.search_match_uploader))
    -- Resolve each scope once, then intersect by video (all scopes must match).
    AND (COALESCE(jsonb_array_length(sqlc.narg('field_clauses')::jsonb), 0) = 0
         OR v.id IN (SELECT video_id FROM field_matches))
    -- Require completed assets. Keep predicates separate so unused filters
    -- disappear from the plan instead of adding per-video conditional subplans.
    AND (NOT COALESCE('context' = ANY(sqlc.narg('required_assets')::text[]), FALSE) OR EXISTS (SELECT 1 FROM context_windows ac WHERE ac.video_id = v.id AND NOT ac.stale))
    AND (NOT COALESCE('transcript' = ANY(sqlc.narg('required_assets')::text[]), FALSE) OR EXISTS (
        -- Keep this a per-candidate probe even when visibility statistics make
        -- hashing all transcripts look cheaper than the partial index.
        SELECT 1 FROM video_transcripts atx
        WHERE atx.video_id = v.id AND btrim(atx.text) <> '' OFFSET 0
    ))
    AND (NOT COALESCE('thumbnail' = ANY(sqlc.narg('required_assets')::text[]), FALSE) OR v.assets_status @> '{"thumbnail":true}'::jsonb)
    AND (NOT COALESCE('preview' = ANY(sqlc.narg('required_assets')::text[]), FALSE) OR v.assets_status @> '{"preview":true}'::jsonb)
    AND (NOT COALESCE('waveform' = ANY(sqlc.narg('required_assets')::text[]), FALSE) OR v.assets_status @> '{"waveform":true}'::jsonb)
    AND (NOT COALESCE('seek' = ANY(sqlc.narg('required_assets')::text[]), FALSE) OR v.assets_status @> '{"seek":true}'::jsonb)
    AND (sqlc.narg('required_assets')::text[] IS NULL OR sqlc.narg('required_assets')::text[] <@ ARRAY['context','transcript','thumbnail','preview','waveform','seek'])
    -- Uploader combobox filter: indexed, case-insensitive prefix; optionally negate it.
    AND (
        sqlc.narg('uploader')::text IS NULL
        OR (
            COALESCE(sqlc.narg('uploader_excluded')::boolean, FALSE) = FALSE
            AND lower(v.uploader) LIKE lower(sqlc.narg('uploader')) || '%'
        )
        OR (
            COALESCE(sqlc.narg('uploader_excluded')::boolean, FALSE) = TRUE
            AND lower(v.uploader) NOT LIKE lower(sqlc.narg('uploader')) || '%'
        )
    )
	-- Channel filter (optional)
	AND (sqlc.narg('channel_id')::text IS NULL OR v.channel_id = sqlc.narg('channel_id'))
    -- First-class creator/channel filters.
    AND (sqlc.narg('creator_id')::uuid IS NULL OR EXISTS (
        SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=sqlc.narg('creator_id')
    ))
    AND (sqlc.narg('channel_row_id')::uuid IS NULL OR v.channel_row_id = sqlc.narg('channel_row_id'))
    -- Duration filter: short=<5min, medium=5-30min, long=>30min
    AND (
        sqlc.narg('duration_filter')::text IS NULL
        OR (sqlc.narg('duration_filter') = 'short' AND v.duration_seconds < 300)
        OR (sqlc.narg('duration_filter') = 'medium' AND v.duration_seconds >= 300 AND v.duration_seconds < 1800)
        OR (sqlc.narg('duration_filter') = 'long' AND v.duration_seconds >= 1800)
    )
    -- Scraped tags filter (any tag matches)
    AND (sqlc.narg('tags')::text[] IS NULL OR v.tags && sqlc.narg('tags')::text[])
    -- User tag filter (video has any of the selected tag ids)
    AND (sqlc.narg('tag_ids')::uuid[] IS NULL OR EXISTS (
        SELECT 1 FROM video_tags vt
        WHERE vt.video_id = v.id AND vt.tag_id = ANY(sqlc.narg('tag_ids')::uuid[])
    ))
    -- Date range (archived or published based on date_type)
    AND (
        sqlc.narg('date_from')::date IS NULL
        OR (sqlc.narg('date_type')::text = 'published' AND v.upload_date >= sqlc.narg('date_from'))
        OR (sqlc.narg('date_type')::text IS DISTINCT FROM 'published' AND v.created_at::date >= sqlc.narg('date_from'))
    )
    AND (
        sqlc.narg('date_to')::date IS NULL
        OR (sqlc.narg('date_type')::text = 'published' AND v.upload_date <= sqlc.narg('date_to'))
        OR (sqlc.narg('date_type')::text IS DISTINCT FROM 'published' AND v.created_at::date <= sqlc.narg('date_to'))
    )
    -- Has clips filter
    AND (sqlc.narg('has_clips')::boolean IS NULL OR sqlc.narg('has_clips') = FALSE
         OR EXISTS (SELECT 1 FROM clips c WHERE c.video_id = v.id))
    -- Has markers filter
    AND (sqlc.narg('has_markers')::boolean IS NULL OR sqlc.narg('has_markers') = FALSE
         OR EXISTS (SELECT 1 FROM markers m WHERE m.video_id = v.id))
    -- Tenant filter: NULL narg is OSS (all videos); RewindLive sets Actor.TenantID.
    AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
    AND (sqlc.narg('mine_user_id')::uuid IS NULL OR EXISTS (SELECT 1 FROM user_videos uv WHERE uv.video_id=v.id AND uv.user_id=sqlc.narg('mine_user_id') AND uv.removed_at IS NULL))
ORDER BY
    CASE WHEN sqlc.arg(sort_order) = 'relevance' THEN r.rank END DESC NULLS LAST,
    -- Date sorts (archived)
    CASE WHEN sqlc.arg(sort_order) = 'newest' THEN v.created_at END DESC NULLS LAST,
    CASE WHEN sqlc.arg(sort_order) = 'oldest' THEN v.created_at END ASC NULLS LAST,
    -- Date sorts (published)
    CASE WHEN sqlc.arg(sort_order) = 'published-newest' THEN v.upload_date END DESC NULLS LAST,
    CASE WHEN sqlc.arg(sort_order) = 'published-oldest' THEN v.upload_date END ASC NULLS LAST,
    -- Title sorts
    CASE WHEN sqlc.arg(sort_order) = 'alpha' THEN v.title END ASC NULLS LAST,
    CASE WHEN sqlc.arg(sort_order) = 'alpha-desc' THEN v.title END DESC NULLS LAST,
    -- Duration sorts
    CASE WHEN sqlc.arg(sort_order) = 'duration' THEN v.duration_seconds END ASC NULLS LAST,
    CASE WHEN sqlc.arg(sort_order) = 'duration-desc' THEN v.duration_seconds END DESC NULLS LAST,
    -- Source file size. Rows with no size sort last.
    CASE WHEN sqlc.arg(sort_order) = 'largest' THEN v.file_size END DESC NULLS LAST,
    -- Activity sorts
    CASE WHEN sqlc.arg(sort_order) = 'most-clips' THEN (SELECT COUNT(*) FROM clips c WHERE c.video_id = v.id) END DESC NULLS LAST,
    CASE WHEN sqlc.arg(sort_order) = 'most-markers' THEN (SELECT COUNT(*) FROM markers m WHERE m.video_id = v.id) END DESC NULLS LAST,
    CASE WHEN sqlc.arg(sort_order) = 'recently-clipped' THEN (SELECT MAX(c.created_at) FROM clips c WHERE c.video_id = v.id) END DESC NULLS LAST,
    CASE WHEN sqlc.arg(sort_order) = 'recently-marked' THEN (SELECT MAX(m.created_at) FROM markers m WHERE m.video_id = v.id) END DESC NULLS LAST,
    -- Default fallback
    v.created_at DESC, v.id
LIMIT sqlc.arg(page_limit)
OFFSET sqlc.arg(page_offset);

-- name: ListLibraryCards :many
-- Only materialize cards for the requested IDs. Always recheck visibility.
WITH params AS (
    SELECT to_tsquery('simple',NULLIF(btrim(sqlc.narg('tsquery')::text),'')) AS tsq,
           NULLIF(btrim(sqlc.narg('query')::text),'') AS raw,
           sqlc.narg('search_in')::text AS search_in,
           coalesce(sqlc.narg('defer_transcript_snippets')::boolean,false) AS defer_transcript_snippets
), page AS (
    SELECT ord, (hit->>'ID')::uuid AS video_id,(hit->>'WindowID')::uuid AS window_id,
        coalesce((hit->>'SearchMatchTitle')::boolean,false) AS search_match_title,
        coalesce((hit->>'SearchMatchUploader')::boolean,false) AS search_match_uploader,
        coalesce((hit->>'SearchMatchDescription')::boolean,false) AS search_match_description,
        coalesce((hit->>'SearchMatchTags')::boolean,false) AS search_match_tags,
        coalesce((hit->>'SearchMatchComment')::boolean,false) AS search_match_comment,
        coalesce((hit->>'SearchMatchTranscript')::boolean,false) AS search_match_transcript,
        coalesce((hit->>'SearchMatchContextWindow')::boolean,false) AS search_match_context_window
    FROM jsonb_array_elements(sqlc.arg(matches)::jsonb) WITH ORDINALITY AS hits(hit,ord)
)

SELECT
    EXISTS (SELECT 1 FROM user_videos uv WHERE uv.video_id=v.id AND uv.user_id=sqlc.narg(library_user_id)::uuid AND uv.removed_at IS NULL)::boolean AS saved_to_mine,
    v.id,
    v.created_at,
    v.title,
    v.uploader,
    v.description,
    v.tags,
    v.media,
    v.format,
    v.upload_date,
    v.duration_seconds,
    v.view_count,
    v.like_count,
    v.comment_count,
    v.thumb_gradient_start,
    v.thumb_gradient_end,
    v.thumb_gradient_angle,
    sqlc.arg(result_count)::bigint AS total_count,
    COALESCE(c.n, 0) AS clip_count,
    COALESCE(m.n, 0) AS marker_count,
    COALESCE(c.latest, '1970-01-01'::timestamptz) AS last_clip_at,
    COALESCE(m.latest, '1970-01-01'::timestamptz) AS last_marker_at,
    COALESCE(u.user_name, 'unknown') AS archived_by_username,
    COALESCE(r.search_match_title, FALSE)::boolean AS search_match_title,
    COALESCE(r.search_match_uploader, FALSE)::boolean AS search_match_uploader,
    COALESCE(r.search_match_description, FALSE)::boolean AS search_match_description,
    COALESCE(r.search_match_tags, FALSE)::boolean AS search_match_tags,
    COALESCE(r.search_match_comment, FALSE)::boolean AS search_match_comment,
    COALESCE(r.search_match_transcript, FALSE)::boolean AS search_match_transcript,
    COALESCE(r.search_match_context_window, FALSE)::boolean AS search_match_context_window,
    COALESCE(CASE
        WHEN p.tsq IS NULL THEN ''
        WHEN r.search_match_transcript AND p.defer_transcript_snippets THEN ''
        WHEN r.search_match_transcript AND (p.search_in IS NULL OR p.search_in = 'transcript') THEN (
            SELECT library_transcript_excerpt(vt.text, p.tsq, p.raw)
            FROM video_transcripts vt
            WHERE vt.video_id = v.id AND vt.search @@ p.tsq
            ORDER BY ts_rank_cd(vt.search, p.tsq) DESC
            LIMIT 1
        )
        WHEN r.search_match_context_window AND p.search_in = 'chapter' THEN (
            SELECT regexp_replace(regexp_replace(ts_headline('simple', concat_ws(': ', cw.title, cw.summary), p.tsq, 'MaxWords=24, MinWords=10, MaxFragments=1'), '</?b>', '', 'g'), '\s+', ' ', 'g')
            FROM context_windows cw WHERE cw.id=r.window_id AND cw.video_id=v.id
              AND NOT cw.stale AND cw.kind='window'
        )
        WHEN r.search_match_context_window AND p.search_in IS NULL THEN (
            SELECT regexp_replace(regexp_replace(ts_headline('simple', concat_ws(': ', cw.title, cw.summary), p.tsq, 'MaxWords=24, MinWords=10, MaxFragments=1'), '</?b>', '', 'g'), '\s+', ' ', 'g')
            FROM context_windows cw
            WHERE cw.video_id = v.id AND NOT cw.stale AND cw.search @@ p.tsq
            ORDER BY ts_rank_cd(cw.search, p.tsq) DESC
            LIMIT 1
        )
        WHEN r.search_match_comment AND p.search_in = 'comments' THEN (
            SELECT regexp_replace(regexp_replace(ts_headline('simple', concat_ws(': ', vc.author, vc.text), p.tsq, 'MaxWords=24, MinWords=10, MaxFragments=1'), '</?b>', '', 'g'), '\s+', ' ', 'g')
            -- Let PostgreSQL combine the video and full-text indexes for rare terms.
            FROM video_comments vc
            WHERE vc.video_id = v.id AND vc.search @@ p.tsq
            LIMIT 1
        )
        WHEN r.search_match_comment AND p.search_in IS NULL THEN (
            SELECT regexp_replace(regexp_replace(ts_headline('simple', concat_ws(': ', vc.author, vc.text), p.tsq, 'MaxWords=24, MinWords=10, MaxFragments=1'), '</?b>', '', 'g'), '\s+', ' ', 'g')
            FROM video_comments vc
            WHERE vc.video_id = v.id AND vc.search @@ p.tsq
            ORDER BY ts_rank_cd(vc.search, p.tsq) DESC
            LIMIT 1
        )
        WHEN r.search_match_description THEN regexp_replace(regexp_replace(ts_headline('simple', v.description, p.tsq, 'MaxWords=24, MinWords=10, MaxFragments=1'), '</?b>', '', 'g'), '\s+', ' ', 'g')
        WHEN r.search_match_tags THEN array_to_string(v.tags, ', ')
        WHEN r.search_match_title THEN v.title
        WHEN r.search_match_uploader THEN v.uploader
    END, '')::text AS search_match_snippet,
    COALESCE(CASE
        WHEN r.search_match_transcript THEN 'transcript'
        WHEN r.search_match_context_window THEN 'context_window'
        WHEN r.search_match_comment THEN 'comment'
        WHEN r.search_match_description THEN 'description'
        WHEN r.search_match_tags THEN 'tags'
        WHEN r.search_match_title THEN 'title'
        WHEN r.search_match_uploader THEN 'uploader'
    END, '')::text AS search_match_snippet_source
FROM page r JOIN videos v ON v.id=r.video_id
CROSS JOIN params p
LEFT JOIN users u ON v.archived_by=u.id
LEFT JOIN LATERAL (SELECT count(*) AS n,max(created_at) AS latest FROM clips WHERE video_id=v.id) c ON true
LEFT JOIN LATERAL (SELECT count(*) AS n,max(created_at) AS latest FROM markers WHERE video_id=v.id) m ON true
WHERE v.deleted_at IS NULL AND v.media <> 'metadata'
  AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
  AND (sqlc.narg('mine_user_id')::uuid IS NULL OR EXISTS (
      SELECT 1 FROM user_videos uv WHERE uv.video_id=v.id AND uv.user_id=sqlc.narg('mine_user_id') AND uv.removed_at IS NULL))
ORDER BY r.ord;

-- ListVideosByUploader is the channel page grid. Equality on uploader, no
-- full-text search, and clip/marker counts only for the rows that are returned.
-- name: ListVideosByUploader :many
SELECT
    EXISTS (SELECT 1 FROM user_videos uv WHERE uv.video_id=v.id AND uv.user_id=sqlc.narg(library_user_id)::uuid AND uv.removed_at IS NULL)::boolean AS saved_to_mine,
    v.id,
    v.created_at,
    v.title,
    v.uploader,
    v.media,
    v.format,
    v.upload_date,
    v.duration_seconds,
    v.view_count,
    v.like_count,
    v.comment_count,
    v.thumb_gradient_start,
    v.thumb_gradient_end,
    v.thumb_gradient_angle,
    COALESCE(u.user_name, 'unknown')::text AS archived_by_username,
    COALESCE((SELECT COUNT(*) FROM clips c WHERE c.video_id = v.id), 0)::bigint AS clip_count,
    COALESCE((SELECT COUNT(*) FROM markers m WHERE m.video_id = v.id), 0)::bigint AS marker_count
FROM videos v
LEFT JOIN users u ON u.id = v.archived_by
WHERE v.uploader = sqlc.arg(uploader)
  AND v.media <> 'metadata'
  AND (sqlc.narg('tenant_id')::uuid IS NULL OR v.tenant_id = sqlc.narg('tenant_id'))
    AND (sqlc.narg('mine_user_id')::uuid IS NULL OR EXISTS (SELECT 1 FROM user_videos uv WHERE uv.video_id=v.id AND uv.user_id=sqlc.narg('mine_user_id') AND uv.removed_at IS NULL))
ORDER BY v.upload_date DESC NULLS LAST, v.created_at DESC
LIMIT sqlc.arg(page_limit);

-- ListCatalogCandidates returns matching metadata-only rows separately from
-- playable video cards. Only metadata rows can be candidates, so each source
-- is narrowed to that set before flags are combined. Comment matches go
-- through catalog_comment_video_ids: one comment has to match the whole
-- tsquery. A per-video lexeme union is exact for one term, a prefix, or OR,
-- and only a prefilter when the query uses AND, a phrase, or negation.
-- Transcript matches go through catalog_transcript_video_ids so the
-- transcript GIN index is used. The metadata join otherwise seq-scans
-- every transcript.
-- name: ListCatalogCandidates :many
WITH params AS NOT MATERIALIZED (
    SELECT NULLIF(btrim(COALESCE(sqlc.narg('tsquery')::text, '')), '') AS tsq
),
q AS NOT MATERIALIZED (
    SELECT tsq, to_tsquery('simple', tsq) AS query,
           COALESCE(sqlc.narg(library_only)::boolean, FALSE) AS library_only
    FROM params
    WHERE tsq IS NOT NULL
),
meta_hits AS (
    SELECT v.id AS video_id
    FROM videos v
    JOIN q ON TRUE
    WHERE v.media = 'metadata'
      AND v.deleted_at IS NULL
      AND v.search @@ q.query
      AND (NOT q.library_only OR (
          v.tenant_id = sqlc.narg('tenant_id')::uuid
          AND (to_tsvector('simple', COALESCE(v.title, '')) @@ q.query
               OR to_tsvector('simple', COALESCE(v.description, '')) @@ q.query)
      ))
),
comment_hits AS (
    SELECT c.video_id
    FROM q
    CROSS JOIN LATERAL catalog_comment_video_ids(q.query, q.tsq) AS c(video_id)
    WHERE NOT q.library_only
),
transcript_hits AS (
    SELECT t.video_id
    FROM q
    CROSS JOIN LATERAL catalog_transcript_video_ids(q.query) AS t(video_id)
    WHERE NOT q.library_only
),
context_hits AS (
    SELECT DISTINCT cw.video_id
    FROM context_windows cw
    JOIN videos v ON v.id = cw.video_id
    JOIN q ON TRUE
    WHERE v.media = 'metadata'
      AND NOT q.library_only
      AND NOT cw.stale
      AND cw.search @@ q.query
),
hits AS (
    SELECT video_id,
           bool_or(kind = 'metadata') AS metadata_match,
           bool_or(kind = 'comment') AS comment_match,
           bool_or(kind = 'transcript') AS transcript_match,
           bool_or(kind = 'context') AS context_window_match
    FROM (
        SELECT video_id, 'metadata'::text AS kind FROM meta_hits
        UNION ALL
        SELECT video_id, 'comment'::text FROM comment_hits
        UNION ALL
        SELECT video_id, 'transcript'::text FROM transcript_hits
        UNION ALL
        SELECT video_id, 'context'::text FROM context_hits
    ) matched
    GROUP BY video_id
)
SELECT v.id, v.title, v.uploader, v.src, v.upload_date, v.duration_seconds,
       v.thumbnail_path, v.thumb_gradient_start, v.thumb_gradient_end, v.thumb_gradient_angle,
       h.metadata_match, h.comment_match, h.transcript_match, h.context_window_match,
       COUNT(*) OVER() AS total_count
FROM videos v JOIN hits h ON h.video_id = v.id
LEFT JOIN channels ch ON ch.id = v.channel_row_id
WHERE v.media = 'metadata'
  AND v.deleted_at IS NULL
  AND (sqlc.narg('uploader')::text IS NULL OR v.uploader ILIKE '%' || sqlc.narg('uploader') || '%')
  AND (COALESCE(cardinality(sqlc.narg('sources')::text[]),0)=0
    OR (h.metadata_match AND 'metadata'=ANY(sqlc.narg('sources')::text[]))
      OR ('title'=ANY(sqlc.narg('sources')::text[]) AND to_tsvector('simple',v.title) @@ to_tsquery('simple',sqlc.narg('tsquery')))
      OR ('description'=ANY(sqlc.narg('sources')::text[]) AND to_tsvector('simple',v.description) @@ to_tsquery('simple',sqlc.narg('tsquery')))
      OR ('uploader'=ANY(sqlc.narg('sources')::text[]) AND to_tsvector('simple',v.uploader) @@ to_tsquery('simple',sqlc.narg('tsquery')))
      OR ('tags'=ANY(sqlc.narg('sources')::text[]) AND to_tsvector('simple',array_to_string(v.tags,' ')) @@ to_tsquery('simple',sqlc.narg('tsquery')))
    OR (h.comment_match AND 'comments'=ANY(sqlc.narg('sources')::text[]))
    OR (h.transcript_match AND 'transcript'=ANY(sqlc.narg('sources')::text[]))
    OR (h.context_window_match AND 'context_windows'=ANY(sqlc.narg('sources')::text[])))
  AND (sqlc.narg('creator_id')::uuid IS NULL OR EXISTS (
      SELECT 1 FROM effective_video_shows evs WHERE evs.video_id=v.id AND evs.show_creator_id=sqlc.narg('creator_id')
  ))
  AND (sqlc.narg('channel_row_id')::uuid IS NULL OR ch.id = sqlc.narg('channel_row_id'))
  AND (sqlc.narg('date_from')::date IS NULL OR v.upload_date >= sqlc.narg('date_from')::date)
  AND (sqlc.narg('date_to')::date IS NULL OR v.upload_date <= sqlc.narg('date_to')::date)
ORDER BY v.upload_date DESC NULLS LAST, v.created_at DESC
LIMIT sqlc.arg(page_limit);

-- ListDistinctUploaders returns unique uploader names for filter dropdown
-- name: ListDistinctUploaders :many
SELECT DISTINCT uploader
FROM videos
WHERE uploader IS NOT NULL AND uploader != ''
ORDER BY uploader ASC
LIMIT 100;

-- name: SearchUploaders :many
SELECT uploader, COUNT(*)::bigint AS video_count
FROM videos
WHERE media <> 'metadata'
  AND uploader <> ''
  AND (
      NULLIF(btrim(sqlc.arg('prefix')::text), '') IS NULL
      OR lower(uploader) LIKE lower(btrim(sqlc.arg('prefix')::text)) || '%'
  )
GROUP BY uploader
ORDER BY COUNT(*) DESC, uploader ASC
LIMIT 50;

-- ListDistinctTags returns unique tags for filter dropdown
-- name: ListDistinctTags :many
SELECT DISTINCT unnest(tags) AS tag
FROM videos
WHERE tags IS NOT NULL AND array_length(tags, 1) > 0
ORDER BY tag ASC
LIMIT 200;

-- ListRecentVideos returns recent videos (by archive date)
-- name: ListRecentVideos :many
SELECT *
FROM videos
WHERE media <> 'metadata'
ORDER BY created_at DESC
LIMIT 15;

-- ListRecentlyPublishedVideos returns videos sorted by original publish date
-- name: ListRecentlyPublishedVideos :many
SELECT *
FROM videos
WHERE media <> 'metadata'
  AND upload_date IS NOT NULL
ORDER BY upload_date DESC
LIMIT 15;

-- GetHomeStats returns aggregate stats for the home page dashboard
-- name: GetHomeStats :one
SELECT
    (SELECT COUNT(*)::bigint FROM videos WHERE deleted_at IS NULL) AS video_count,
    (SELECT COUNT(*)::bigint FROM clips) AS clip_count,
    (SELECT COUNT(*)::bigint FROM stitch_projects) AS stitch_count,
    (SELECT COALESCE(SUM(file_size), 0)::bigint FROM videos WHERE deleted_at IS NULL AND file_size IS NOT NULL) AS storage_bytes,
    (SELECT COALESCE(SUM(duration_seconds), 0)::bigint FROM videos WHERE deleted_at IS NULL AND duration_seconds IS NOT NULL) AS total_duration_seconds;

-- ListRecentClips returns recently created clips with their source video title
-- name: ListRecentClips :many
SELECT
    c.id,
    c.video_id,
    c.title AS clip_title,
    c.start_ts,
    c.end_ts,
    c.duration,
    c.color,
    c.created_at,
    v.title AS video_title
FROM clips c
JOIN videos v ON v.id = c.video_id
ORDER BY c.created_at DESC
LIMIT 8;

-- GetVideoByID returns a video by ID
-- name: GetVideoByID :one
SELECT *
FROM videos
WHERE id = sqlc.arg(id) AND deleted_at IS NULL;

-- GetVideoEffectiveCreatorID is the deterministic default for existing
-- single-creator consumers: earliest explicit link, then channel fallback.
-- name: GetVideoEffectiveCreatorID :one
SELECT evs.show_creator_id AS effective_creator_id
FROM videos v
LEFT JOIN LATERAL (
    SELECT show_creator_id FROM effective_video_shows
    WHERE video_id=v.id ORDER BY created_at NULLS LAST,show_creator_id LIMIT 1
) evs ON true
WHERE v.id = sqlc.arg(id);

-- ListDownloadJobsByVideoID returns all download jobs for a video.
-- Matches by video_id FK or by URL matching the video's src column.
-- name: ListDownloadJobsByVideoID :many
SELECT *
FROM download_jobs
WHERE video_id = sqlc.arg(video_id)
   OR (md5(url) = md5(sqlc.arg(video_src)::text) AND url = sqlc.arg(video_src))
ORDER BY created_at DESC;

-- ListIngestJobsByDownloadJobIDs returns ingest jobs for a set of download job IDs.
-- name: ListIngestJobsByDownloadJobIDs :many
SELECT ij.*
FROM ingest_jobs ij
WHERE ij.download_job_id = ANY(sqlc.arg(download_job_ids)::uuid[])
ORDER BY ij.created_at DESC;

-- name: ListLibraryCoverageSpans :many
SELECT video_id, start_ts, end_ts FROM library_chapters
WHERE video_id = ANY(sqlc.arg(video_ids)::uuid[]);

-- name: ListLibraryTranscriptSummaries :many
-- Match GetVideoTranscriptsBatch's language preference. Only load unsummarized
-- cues for legacy catalog rows promoted to playable after the backfill.
WITH preferred AS MATERIALIZED (
    SELECT DISTINCT ON (video_id) id, video_id, coverage, text, cues
    FROM video_transcripts
    WHERE video_id = ANY(sqlc.arg(video_ids)::uuid[]) AND lang::text NOT LIKE '%-x-ytauto'
    ORDER BY video_id, CASE WHEN lang::text='en' THEN 0 ELSE 1 END, lang
)
SELECT t.video_id, t.coverage, s.has_speech, s.cue_end,
       CASE WHEN s.transcript_id IS NULL THEN t.text ELSE '' END::text AS unsummarized_text,
       CASE WHEN s.transcript_id IS NULL THEN t.cues ELSE '[]'::jsonb END::jsonb AS unsummarized_cues
FROM preferred t LEFT JOIN library_transcript_summary s ON s.transcript_id = t.id;

-- name: ListLibraryTranscriptSnippets :many
-- Ready filtering may examine 2,000 candidates. Read and tokenize the full
-- transcript only for the videos on the visible page, after coverage checks.
SELECT ids.video_id::uuid AS video_id,
       library_transcript_excerpt(best.text, p.tsq, sqlc.arg(raw_query)::text)::text AS snippet
FROM unnest(sqlc.arg(video_ids)::uuid[]) AS ids(video_id)
CROSS JOIN (SELECT to_tsquery('simple', sqlc.arg(tsquery)::text) AS tsq) p
CROSS JOIN LATERAL (
    SELECT vt.text FROM video_transcripts vt WHERE vt.id=(
        SELECT pt.transcript_id FROM playable_transcripts pt
        WHERE pt.video_id=ids.video_id AND pt.search @@ p.tsq
        ORDER BY ts_rank_cd(pt.search, p.tsq) DESC,pt.transcript_id LIMIT 1
    )
) best;

-- name: LibraryTranscriptRevision :one
-- Each projected vector has a unique sequence number. Hashing the ordered
-- set catches removals and out-of-order commits without a shared write lock.
SELECT md5(coalesce(string_agg(revision::text, ',' ORDER BY revision), ''))::text AS revision
FROM playable_transcripts WHERE tenant_id = sqlc.arg(tenant_id)::uuid;

-- name: UseLibrarySearchPlan :exec
-- A cached generic plan cannot distinguish a rare phrase from a very common
-- prefix. Scope the custom plan to this read-only transaction.
-- The small vector heap hides the cost of reading its large TOAST values.
-- Use the measured cost for the local transcript index on selective queries.
-- This setting expires at transaction end and never raises a lower site cost.
SELECT set_config('plan_cache_mode', 'force_custom_plan', true),
       CASE WHEN sqlc.arg(transcript_search)::boolean THEN
         set_config('random_page_cost', least(current_setting('random_page_cost')::numeric,1.25)::text,true)
       END;

-- name: LibraryTranscriptHits :one
-- Match the canonical tsquery, including whether it is an exact word or
-- a prefix. Non-dictionary queries retain the GIN / custom plan path.
WITH selected AS MATERIALIZED (
    SELECT slot FROM library_rank_terms
    WHERE query_text=to_tsquery('simple',sqlc.arg(tsquery)::text)::text
), position_keys AS MATERIALIZED (
    SELECT CASE WHEN NOT EXISTS (SELECT 1 FROM selected)
                THEN library_query_keys(sqlc.arg(tsquery)::text) END AS keys
), partial_vectors AS MATERIALIZED (
    -- Assemble only requested groups, preserving the original word offsets.
    -- Require all groups and recheck the complete query before ranking.
    SELECT h.video_id,h.transcript_id,string_agg(h.fragment,' ')::tsvector AS doc
    FROM library_transcript_positions h
    WHERE h.tenant_id=sqlc.arg(tenant_id)::uuid
      AND (SELECT keys IS NOT NULL FROM position_keys)
      AND h.prefix=ANY((SELECT keys FROM position_keys)::text[])
    GROUP BY h.video_id,h.transcript_id
    HAVING count(*)=(SELECT cardinality(keys) FROM position_keys)
), candidates AS (
    SELECT s.video_id,s.transcript_id,s.scores[t.slot] AS score
    FROM selected t CROSS JOIN library_transcript_scores s
    WHERE s.tenant_id=sqlc.arg(tenant_id)::uuid AND s.scores[t.slot] IS NOT NULL
    UNION ALL
    SELECT v.video_id,v.transcript_id,ts_rank_cd(v.doc,to_tsquery('simple',sqlc.arg(tsquery)::text))
    FROM partial_vectors v WHERE v.doc @@ to_tsquery('simple',sqlc.arg(tsquery)::text)
    UNION ALL
    SELECT pt.video_id,pt.transcript_id,ts_rank_cd(pt.search,to_tsquery('simple',sqlc.arg(tsquery)::text))
    FROM playable_transcripts pt
    WHERE NOT EXISTS (SELECT 1 FROM selected) AND (SELECT keys IS NULL FROM position_keys)
      AND pt.tenant_id=sqlc.arg(tenant_id)::uuid
      AND pt.search @@ to_tsquery('simple',sqlc.arg(tsquery)::text)
), best AS (
    SELECT DISTINCT ON (video_id) video_id,transcript_id,score
    FROM candidates ORDER BY video_id,score DESC,transcript_id
)
SELECT coalesce(jsonb_agg(jsonb_build_array(video_id,score*3,transcript_id)), '[]'::jsonb)::jsonb AS hits
FROM best;

-- name: ListMatchedTranscriptExcerpts :many
-- The winner was determined alongside ranking, in this same snapshot.
-- Keep the full transcript lookup inside COALESCE to avoid a heap read
-- for common words that match near the beginning.
SELECT o.transcript_id,coalesce(
    library_opening_excerpt(o.opening,p.tsq,p.raw_query),
    (SELECT library_transcript_excerpt(t.text,p.tsq,p.raw_query)
     FROM video_transcripts t WHERE t.id=o.transcript_id)
)::text AS snippet
FROM library_transcript_openings o
CROSS JOIN (SELECT to_tsquery('simple',sqlc.arg(tsquery)::text) AS tsq,
                   sqlc.arg(raw_query)::text AS raw_query) p
WHERE o.transcript_id=ANY(sqlc.arg(transcript_ids)::uuid[]);

-- name: LibraryPageRevision :one
SELECT md5(coalesce(string_agg(slot::text || ':' || src.key || ':' || src.value, ',' ORDER BY slot,src.key),''))::text AS revision
FROM library_page_versions v CROSS JOIN LATERAL jsonb_each_text(v.sources) AS src
WHERE src.key = ANY(sqlc.arg(dependencies)::text[]);
