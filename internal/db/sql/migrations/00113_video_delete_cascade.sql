-- +goose Up
-- Deleting a recording must remove its visual index. Those foreign keys
-- were created without ON DELETE CASCADE, so the library delete rolled back
-- and the row stayed.
ALTER TABLE visual_frame_embeddings DROP CONSTRAINT visual_frame_embeddings_set_id_fkey;
ALTER TABLE visual_frame_embeddings
    ADD CONSTRAINT visual_frame_embeddings_set_id_fkey
    FOREIGN KEY (set_id) REFERENCES visual_index_sets(id) ON DELETE CASCADE;

ALTER TABLE visual_index_sets DROP CONSTRAINT visual_index_sets_video_id_fkey;
ALTER TABLE visual_index_sets
    ADD CONSTRAINT visual_index_sets_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id) ON DELETE CASCADE;

ALTER TABLE face_observations DROP CONSTRAINT face_observations_set_id_fkey;
ALTER TABLE face_observations
    ADD CONSTRAINT face_observations_set_id_fkey
    FOREIGN KEY (set_id) REFERENCES face_index_sets(id) ON DELETE CASCADE;

ALTER TABLE people DROP CONSTRAINT people_representative_id_fkey;
ALTER TABLE people
    ADD CONSTRAINT people_representative_id_fkey
    FOREIGN KEY (representative_id) REFERENCES face_observations(id) ON DELETE SET NULL;

ALTER TABLE face_index_sets DROP CONSTRAINT face_index_sets_video_id_fkey;
ALTER TABLE face_index_sets
    ADD CONSTRAINT face_index_sets_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id) ON DELETE CASCADE;

ALTER TABLE face_corrections DROP CONSTRAINT face_corrections_video_id_fkey;
ALTER TABLE face_corrections
    ADD CONSTRAINT face_corrections_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id) ON DELETE CASCADE;

ALTER TABLE face_index_selections DROP CONSTRAINT face_index_selections_video_id_fkey;
ALTER TABLE face_index_selections
    ADD CONSTRAINT face_index_selections_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id) ON DELETE CASCADE;

ALTER TABLE compilation_plan_segments DROP CONSTRAINT compilation_plan_segments_video_id_fkey;
ALTER TABLE compilation_plan_segments
    ADD CONSTRAINT compilation_plan_segments_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id) ON DELETE CASCADE;

ALTER TABLE compilation_execution_segments DROP CONSTRAINT compilation_execution_segments_video_id_fkey;
ALTER TABLE compilation_execution_segments
    ADD CONSTRAINT compilation_execution_segments_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id) ON DELETE CASCADE;

ALTER TABLE vision_asset_checks DROP CONSTRAINT vision_asset_checks_video_id_fkey;
ALTER TABLE vision_asset_checks
    ADD CONSTRAINT vision_asset_checks_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id) ON DELETE CASCADE;

-- +goose Down
ALTER TABLE vision_asset_checks DROP CONSTRAINT vision_asset_checks_video_id_fkey;
ALTER TABLE vision_asset_checks
    ADD CONSTRAINT vision_asset_checks_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id);

ALTER TABLE compilation_execution_segments DROP CONSTRAINT compilation_execution_segments_video_id_fkey;
ALTER TABLE compilation_execution_segments
    ADD CONSTRAINT compilation_execution_segments_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id);

ALTER TABLE compilation_plan_segments DROP CONSTRAINT compilation_plan_segments_video_id_fkey;
ALTER TABLE compilation_plan_segments
    ADD CONSTRAINT compilation_plan_segments_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id);

ALTER TABLE face_index_selections DROP CONSTRAINT face_index_selections_video_id_fkey;
ALTER TABLE face_index_selections
    ADD CONSTRAINT face_index_selections_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id);

ALTER TABLE face_corrections DROP CONSTRAINT face_corrections_video_id_fkey;
ALTER TABLE face_corrections
    ADD CONSTRAINT face_corrections_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id);

ALTER TABLE face_index_sets DROP CONSTRAINT face_index_sets_video_id_fkey;
ALTER TABLE face_index_sets
    ADD CONSTRAINT face_index_sets_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id);

ALTER TABLE people DROP CONSTRAINT people_representative_id_fkey;
ALTER TABLE people
    ADD CONSTRAINT people_representative_id_fkey
    FOREIGN KEY (representative_id) REFERENCES face_observations(id);

ALTER TABLE face_observations DROP CONSTRAINT face_observations_set_id_fkey;
ALTER TABLE face_observations
    ADD CONSTRAINT face_observations_set_id_fkey
    FOREIGN KEY (set_id) REFERENCES face_index_sets(id);

ALTER TABLE visual_index_sets DROP CONSTRAINT visual_index_sets_video_id_fkey;
ALTER TABLE visual_index_sets
    ADD CONSTRAINT visual_index_sets_video_id_fkey
    FOREIGN KEY (video_id) REFERENCES videos(id);

ALTER TABLE visual_frame_embeddings DROP CONSTRAINT visual_frame_embeddings_set_id_fkey;
ALTER TABLE visual_frame_embeddings
    ADD CONSTRAINT visual_frame_embeddings_set_id_fkey
    FOREIGN KEY (set_id) REFERENCES visual_index_sets(id);
