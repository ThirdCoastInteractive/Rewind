-- Queries moved out of internal/wiki/stats.go.
-- The SQL text matches the previous Go statement.

-- source: refreshTopicStatsSQL
-- name: RefreshTopicStats :exec
WITH asked AS (
    SELECT DISTINCT slug AS topic_slug
    FROM unnest($2::text[]) AS slug
    WHERE slug <> ''
),
base AS (
    SELECT cwt.tenant_id, cwt.topic_slug, cw.video_id, cw.title, cw.start_ts, cw.end_ts,
           v.uploader, v.upload_date, cwt.kept, cwt.match_score, cwt.suggested_topic
    FROM context_window_topics cwt
    JOIN context_windows cw ON cw.id = cwt.window_id AND NOT cw.stale AND cw.kind = 'window'
    JOIN videos v ON v.id = cw.video_id AND v.tenant_id = cwt.tenant_id
    WHERE cwt.tenant_id = $1
      AND cwt.topic_slug = ANY($2::text[])
),
agg AS (
    SELECT tenant_id, topic_slug,
           count(*)::int AS window_count,
           count(DISTINCT uploader) FILTER (WHERE uploader <> '')::int AS channel_count,
           count(DISTINCT video_id)::int AS episode_count,
           round(coalesce(sum(GREATEST(end_ts - start_ts, 0)), 0))::int AS runtime_seconds,
           count(*) FILTER (WHERE kept OR match_score >= 0.6)::int AS confident_count,
           count(*) FILTER (WHERE NOT kept AND match_score < 0.6 AND suggested_topic <> '')::int AS weak_count,
           max(upload_date::timestamptz) AS last_moment_at
    FROM base
    GROUP BY tenant_id, topic_slug
),
tops AS (
    SELECT DISTINCT ON (tenant_id, topic_slug)
           tenant_id, topic_slug, uploader AS top_channel, count(*)::int AS top_channel_count
    FROM base
    WHERE uploader <> ''
    GROUP BY tenant_id, topic_slug, uploader
    ORDER BY tenant_id, topic_slug, count(*) DESC, uploader
),
samples AS (
    SELECT tenant_id, topic_slug, string_agg(title, E'\n' ORDER BY ord) AS sample_titles
    FROM (
        SELECT tenant_id, topic_slug, title,
               row_number() OVER (
                   PARTITION BY tenant_id, topic_slug
                   ORDER BY upload_date DESC NULLS LAST, start_ts DESC
               ) AS ord
        FROM base
    ) ranked
    WHERE ord <= 3
    GROUP BY tenant_id, topic_slug
)
UPDATE wiki_pages p
SET window_count = coalesce(a.window_count, 0),
    channel_count = coalesce(a.channel_count, 0),
    episode_count = coalesce(a.episode_count, 0),
    runtime_seconds = coalesce(a.runtime_seconds, 0),
    confident_count = coalesce(a.confident_count, 0),
    weak_count = coalesce(a.weak_count, 0),
    last_moment_at = a.last_moment_at,
    top_channel = coalesce(t.top_channel, ''),
    top_channel_count = coalesce(t.top_channel_count, 0),
    sample_titles = coalesce(s.sample_titles, '')
FROM asked u
LEFT JOIN agg a ON a.tenant_id = $1 AND a.topic_slug = u.topic_slug
LEFT JOIN tops t ON t.tenant_id = a.tenant_id AND t.topic_slug = a.topic_slug
LEFT JOIN samples s ON s.tenant_id = a.tenant_id AND s.topic_slug = a.topic_slug
WHERE p.tree = 'topic'
  AND p.tenant_id = $1
  AND p.slug = u.topic_slug;
