-- +goose Up
-- Serialize new references with storage cleanup before media is removed.
CREATE TRIGGER storage_guard_clip_range_claims
BEFORE INSERT OR UPDATE ON clip_range_claims
FOR EACH ROW EXECUTE FUNCTION storage_guard_video_reference('video_id');

CREATE TRIGGER storage_guard_live_speaker_state
BEFORE INSERT OR UPDATE ON live_speaker_state
FOR EACH ROW EXECUTE FUNCTION storage_guard_video_reference('video_id');

CREATE TRIGGER storage_guard_overlap_readings
BEFORE INSERT OR UPDATE ON overlap_readings
FOR EACH ROW EXECUTE FUNCTION storage_guard_video_reference('video_id');

CREATE TRIGGER storage_guard_voice_regions
BEFORE INSERT OR UPDATE ON voice_regions
FOR EACH ROW EXECUTE FUNCTION storage_guard_video_reference('video_id');

-- +goose Down
DROP TRIGGER storage_guard_voice_regions ON voice_regions;
DROP TRIGGER storage_guard_overlap_readings ON overlap_readings;
DROP TRIGGER storage_guard_live_speaker_state ON live_speaker_state;
DROP TRIGGER storage_guard_clip_range_claims ON clip_range_claims;
