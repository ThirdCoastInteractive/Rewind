-- +goose Up
CREATE TRIGGER storage_guard_requested_video_context
BEFORE INSERT OR UPDATE ON requested_video_context
FOR EACH ROW EXECUTE FUNCTION storage_guard_video_reference('video_id');

-- +goose Down
DROP TRIGGER storage_guard_requested_video_context ON requested_video_context;
