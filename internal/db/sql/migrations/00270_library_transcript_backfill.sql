-- +goose Up
-- Run after the trigger commits so the backfill does not block transcript writes.
-- A concurrent replacement wins. Catalog-only rows can be summarized on read.
INSERT INTO library_transcript_summary (transcript_id, has_speech, cue_end)
SELECT t.id, s.has_speech, s.cue_end
FROM video_transcripts t JOIN videos v ON v.id = t.video_id
CROSS JOIN LATERAL library_cue_summary(t.text, t.cues) s
WHERE v.deleted_at IS NULL AND v.media <> 'metadata' AND t.lang::text NOT LIKE '%-x-ytauto'
ON CONFLICT DO NOTHING;

-- +goose Down
-- The preceding migration owns the derived rows.
SELECT 1;
