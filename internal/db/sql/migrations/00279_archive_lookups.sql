-- +goose Up
-- Keep derived language metadata out of the multi-megabyte repair
-- snapshots. Existing rows work immediately through the JSON fallback.
-- scripts/backfill-repair-languages.sql can populate them online.
CREATE TABLE transcript_repair_languages (
    job_id uuid PRIMARY KEY REFERENCES transcript_repair_backups(job_id) ON DELETE CASCADE,
    lang text
);
-- +goose StatementBegin
CREATE FUNCTION sync_repair_language() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO transcript_repair_languages(job_id,lang) VALUES(NEW.job_id,NEW.transcript->>'lang')
    ON CONFLICT (job_id) DO UPDATE SET lang=excluded.lang;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER repair_language_change AFTER INSERT OR UPDATE OF transcript ON transcript_repair_backups
    FOR EACH ROW EXECUTE FUNCTION sync_repair_language();

CREATE OR REPLACE VIEW archive_caption_coverage AS
SELECT v.id AS video_id, v.created_at,
    CASE
        WHEN t.analysis_ready AND t.has_speech THEN 'ready'
        WHEN t.analysis_ready OR (job.status = 'succeeded' AND (job.last_error LIKE 'no audio stream%' OR t.legacy_silence)) THEN 'no_speech'
        WHEN COALESCE(v.duration_seconds, 0) <= 0 AND t.has_speech THEN 'ready'
        WHEN v.automation_hold->'kinds' ?| ARRAY['all', 'transcribe'] OR job.status = 'paused' THEN 'held'
        WHEN job.status IN ('queued', 'processing', 'retry_wait', 'waiting_assets', 'waiting_model') THEN 'pending'
        WHEN job.status = 'cancelled' THEN 'stopped'
        WHEN job.id IS NULL THEN 'missing'
        WHEN EXISTS (
            SELECT 1 FROM ml_jobs retry WHERE retry.video_id = v.id AND retry.kind = 'transcribe'
              AND retry.prompt_version = 'asr-v1:retry' AND retry.range_start IS NULL AND retry.range_end IS NULL
              AND NOT retry.repair_transcript
        ) THEN 'needs_attention'
        ELSE 'needs_recovery'
    END AS state
FROM videos v
LEFT JOIN LATERAL (
    SELECT t.analysis_ready,
        f.normalized NOT IN ('', 'no audio', 'blank_audio', 'blank audio', 'silence') AS has_speech,
        (t.coverage IS NULL OR t.coverage = 'null'::jsonb)
          AND f.normalized IN ('no audio', 'blank_audio', 'blank audio', 'silence') AS legacy_silence
    FROM video_transcripts t
    LEFT JOIN library_transcript_openings o ON o.transcript_id=t.id
    -- None of the legacy silence markers exceeds eleven characters.
    -- A longer trimmed prefix proves speech. For short or ambiguous
    -- prefixes (including padded markers), inspect the complete text.
    CROSS JOIN LATERAL (
        SELECT CASE WHEN length(btrim(o.opening, ' [](){}'))>11 THEN 'speech'
                    ELSE lower(btrim(t.text, ' [](){}')) END AS normalized
    ) f
    WHERE t.video_id = v.id AND t.lang::text NOT LIKE '%-x-ytauto'
    ORDER BY CASE WHEN t.lang::text = 'en' THEN 0 ELSE 1 END, t.lang LIMIT 1
) t ON true
LEFT JOIN LATERAL (
    SELECT j.id, j.status, j.last_error
    FROM ml_jobs j WHERE j.video_id = v.id AND j.kind = 'transcribe'
      AND j.range_start IS NULL AND j.range_end IS NULL AND NOT j.repair_transcript
    ORDER BY (j.status IN ('queued', 'processing', 'retry_wait', 'waiting_assets', 'waiting_model', 'paused')) DESC,
             (j.status = 'superseded'), j.updated_at DESC, j.id
    LIMIT 1
) job ON true
WHERE v.deleted_at IS NULL AND NOT v.ingest_open AND v.media <> 'metadata'
  AND NULLIF(btrim(v.video_path), '') IS NOT NULL;

-- +goose Down
DROP TRIGGER repair_language_change ON transcript_repair_backups;
DROP FUNCTION sync_repair_language();
DROP TABLE transcript_repair_languages;

CREATE OR REPLACE VIEW archive_caption_coverage AS
SELECT v.id AS video_id, v.created_at,
    CASE
        WHEN t.analysis_ready AND t.has_speech THEN 'ready'
        WHEN t.analysis_ready OR (job.status = 'succeeded' AND (job.last_error LIKE 'no audio stream%' OR t.legacy_silence)) THEN 'no_speech'
        WHEN COALESCE(v.duration_seconds, 0) <= 0 AND t.has_speech THEN 'ready'
        WHEN v.automation_hold->'kinds' ?| ARRAY['all', 'transcribe'] OR job.status = 'paused' THEN 'held'
        WHEN job.status IN ('queued', 'processing', 'retry_wait', 'waiting_assets', 'waiting_model') THEN 'pending'
        WHEN job.status = 'cancelled' THEN 'stopped'
        WHEN job.id IS NULL THEN 'missing'
        WHEN EXISTS (
            SELECT 1 FROM ml_jobs retry WHERE retry.video_id = v.id AND retry.kind = 'transcribe'
              AND retry.prompt_version = 'asr-v1:retry' AND retry.range_start IS NULL AND retry.range_end IS NULL
              AND NOT retry.repair_transcript
        ) THEN 'needs_attention'
        ELSE 'needs_recovery'
    END AS state
FROM videos v
LEFT JOIN LATERAL (
    SELECT t.analysis_ready,
        lower(btrim(t.text, ' [](){}')) NOT IN ('', 'no audio', 'blank_audio', 'blank audio', 'silence') AS has_speech,
        (t.coverage IS NULL OR t.coverage = 'null'::jsonb)
          AND lower(btrim(t.text, ' [](){}')) IN ('no audio', 'blank_audio', 'blank audio', 'silence') AS legacy_silence
    FROM video_transcripts t WHERE t.video_id = v.id AND t.lang::text NOT LIKE '%-x-ytauto'
    ORDER BY CASE WHEN t.lang::text = 'en' THEN 0 ELSE 1 END, t.lang LIMIT 1
) t ON true
LEFT JOIN LATERAL (
    SELECT j.id, j.status, j.last_error
    FROM ml_jobs j WHERE j.video_id = v.id AND j.kind = 'transcribe'
      AND j.range_start IS NULL AND j.range_end IS NULL AND NOT j.repair_transcript
    ORDER BY (j.status IN ('queued', 'processing', 'retry_wait', 'waiting_assets', 'waiting_model', 'paused')) DESC,
             (j.status = 'superseded'), j.updated_at DESC, j.id
    LIMIT 1
) job ON true
WHERE v.deleted_at IS NULL AND NOT v.ingest_open AND v.media <> 'metadata'
  AND NULLIF(btrim(v.video_path), '') IS NOT NULL;
