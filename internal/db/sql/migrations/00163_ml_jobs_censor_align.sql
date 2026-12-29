-- +goose Up
-- censor_align writes word times onto the repaired video transcript.
-- Priority stays under 200 so a worker can claim it. One kind, one queue.
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment','voice_match',
             'censor_align')
);

-- +goose Down
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment','voice_match')
);
