-- +goose Up
-- Older Rumble cursors counted playlist entries; the HTML crawler counts pages.
-- Reset terminal cursors too: a later retry must use the new units.
-- Preserve terminal status, attempts, errors, and completion history.
UPDATE catalog_crawls SET next_page_index = 1
WHERE lower(btrim(platform)) = 'rumble';

-- Paused crawls remain paused; other unfinished feeds resume from page one.
UPDATE catalog_crawls
SET next_page_index = 1,
    status = CASE WHEN status = 'paused' THEN 'paused' ELSE 'queued' END,
    locked_at = NULL, locked_by = '', retry_at = NULL,
    attempts = 0, last_error = '', updated_at = NOW()
WHERE lower(btrim(platform)) = 'rumble'
  AND status IN ('queued', 'running', 'paused', 'retry_wait');

-- +goose Down
-- Old cursor units cannot be reconstructed after pages have been processed.
-- Rewalking is safe for the former playlist crawler too.
UPDATE catalog_crawls SET next_page_index = 1
WHERE lower(btrim(platform)) = 'rumble';

UPDATE catalog_crawls
SET next_page_index = 1,
    status = CASE WHEN status = 'paused' THEN 'paused' ELSE 'queued' END,
    locked_at = NULL, locked_by = '', retry_at = NULL,
    attempts = 0, last_error = '', updated_at = NOW()
WHERE lower(btrim(platform)) = 'rumble'
  AND status IN ('queued', 'running', 'paused', 'retry_wait');
