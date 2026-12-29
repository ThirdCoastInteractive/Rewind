-- +goose NO TRANSACTION
-- +goose Up
-- This is a membership test. Only live-chat rows need entries, and repeated
-- video IDs can share btree posting lists regardless of chat source.
CREATE INDEX CONCURRENTLY IF NOT EXISTS video_comments_live_chat_video_idx
    ON video_comments(video_id)
    WHERE source IN ('youtube.com/live_chat', 'kick.com/live_chat', 'twitch.tv/live_chat');

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS video_comments_live_chat_video_idx;
