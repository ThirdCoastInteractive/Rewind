-- +goose Up
-- Serialize assignment links with destructive storage cleanup. The foreign
-- key alone would reject deletion only after the media file was removed.
CREATE TRIGGER storage_guard_editorial_sources
BEFORE INSERT OR UPDATE ON editorial_sources
FOR EACH ROW EXECUTE FUNCTION storage_guard_video_reference('video_id');

-- +goose Down
DROP TRIGGER storage_guard_editorial_sources ON editorial_sources;
