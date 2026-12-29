-- +goose NO TRANSACTION

-- +goose Up
-- The jobs page walks active jobs newest-first, stopping at 100 group winners.
-- Keep that chronology walk bounded without indexing the large URL payload.
CREATE INDEX CONCURRENTLY IF NOT EXISTS download_jobs_active_recent_idx
    ON download_jobs (created_at DESC, id DESC)
    WHERE archived = FALSE;

-- The fixed-size digest keeps unusually long URLs within PostgreSQL's B-tree
-- key limit. Queries also compare the full normalized URL after the digest so
-- a digest collision cannot merge groups.
CREATE INDEX CONCURRENTLY IF NOT EXISTS download_jobs_active_normalized_url_idx
    ON download_jobs (
        kind,
        md5(
            CASE
                WHEN btrim(url) ~* '^https?://([a-z0-9-]+\.)*(twitter\.com|x\.com)(/|[?#]|$)'
                THEN 'https://x.com' || regexp_replace(
                    split_part(split_part(regexp_replace(btrim(url), '^https?://[^/]+', ''), '?', 1), '#', 1),
                    '/+$', ''
                )
                ELSE btrim(url)
            END
        ),
        created_at DESC,
        id DESC
    )
    WHERE archived = FALSE;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS download_jobs_active_normalized_url_idx;
DROP INDEX CONCURRENTLY IF EXISTS download_jobs_active_recent_idx;
