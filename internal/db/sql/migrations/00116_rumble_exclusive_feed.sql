-- +goose Up
-- Rumble premium tab. videos, shorts, and streams stay the other three feeds.
ALTER TABLE catalog_crawls DROP CONSTRAINT catalog_crawls_feed_kind_check;
ALTER TABLE catalog_crawls ADD CONSTRAINT catalog_crawls_feed_kind_check
    CHECK (feed_kind IN ('videos', 'shorts', 'streams', 'exclusive'));

-- +goose Down
DELETE FROM catalog_crawls WHERE feed_kind = 'exclusive';
ALTER TABLE catalog_crawls DROP CONSTRAINT catalog_crawls_feed_kind_check;
ALTER TABLE catalog_crawls ADD CONSTRAINT catalog_crawls_feed_kind_check
    CHECK (feed_kind IN ('videos', 'shorts', 'streams'));
