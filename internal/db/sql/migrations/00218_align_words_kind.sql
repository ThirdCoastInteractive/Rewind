-- +goose Up
-- align_words timestamps existing cue text. It does not run a new recognition pass.
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment','voice_match',
             'align_words')
);

-- +goose Down
DELETE FROM ml_jobs WHERE kind = 'align_words';
ALTER TABLE ml_jobs DROP CONSTRAINT IF EXISTS ml_jobs_kind_check;
ALTER TABLE ml_jobs ADD CONSTRAINT ml_jobs_kind_check CHECK (
    kind IN ('transcribe','refine_boundaries','context_windows','visual_index','face_index',
             'comment_classify','speech_tone','diarize','audio_events','clip_judgment','voice_match')
);
