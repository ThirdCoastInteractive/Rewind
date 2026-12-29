-- Optional online backfill after migration 279. Only derived rows are
-- inserted. A concurrent trigger's newer value always takes precedence.
INSERT INTO transcript_repair_languages(job_id,lang)
SELECT b.job_id,b.transcript->>'lang'
FROM transcript_repair_backups b
WHERE NOT EXISTS (SELECT FROM transcript_repair_languages l WHERE l.job_id=b.job_id)
ON CONFLICT (job_id) DO NOTHING;
ANALYZE transcript_repair_languages;
