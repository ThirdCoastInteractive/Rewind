-- Inspect outside a transaction, then lock the exact candidate again after
-- measurement. The normal claim charges the next attempt.
-- name: NextStoppedTimingExport :one
SELECT j.id, j.updated_at, j.censor_result,
       COALESCE(j.document_snapshot #>> '{options,censor}', j.render_options ->> 'censor', '')::text AS censor_options,
       v.id AS video_id, COALESCE(v.video_path,'')::text AS video_path, v.file_hash,
       t.id AS transcript_id, t.updated_at AS transcript_at
FROM stitch_jobs j
JOIN stitch_projects p ON p.id=j.project_id AND p.revision=j.project_revision
JOIN videos v ON v.id=substring(COALESCE(j.censor_result #>> '{unconfirmed_words,0,video_id}',
                                   j.censor_result #>> '{unaligned_words,0,video_id}')
                                   FROM '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$')::uuid
JOIN video_transcripts t ON t.video_id=v.id AND t.source='whisper' AND t.analysis_ready
WHERE (sqlc.narg(job_id)::uuid IS NULL OR j.id=sqlc.narg(job_id))
  AND j.status='error' AND COALESCE(j.render_kind,'export')='export'
  AND j.created_at > now()-interval '72 hours' AND j.updated_at < now()-interval '1 minute'
  AND (starts_with(j.last_error,'censor preflight: unconfirmed source timing (')
    OR starts_with(j.last_error,'censor preflight: missing word timing ('))
  AND j.attempts BETWEEN 1 AND 4 AND j.cancel_requested_at IS NULL
  AND j.superseded_at IS NULL AND j.superseded_by IS NULL AND j.file_deleted_at IS NULL
  AND j.locked_at IS NULL AND COALESCE(j.locked_by,'')='' AND j.pid IS NULL
  AND COALESCE(j.hold_reason,'')='' AND j.depends_on IS NULL
  AND (COALESCE(p.review_status,'')='' OR (p.review_status='upload' AND p.upload_ready_revision=j.project_revision))
  AND NOT EXISTS (SELECT 1 FROM stitch_jobs n WHERE n.project_id=j.project_id AND n.id<>j.id
                  AND COALESCE(n.render_kind,'export')='export'
                  AND (n.created_at>=j.created_at OR (n.project_revision=j.project_revision AND n.status IN ('ready','queued','processing'))))
  AND NOT EXISTS (SELECT 1 FROM stitch_export_attempts a WHERE a.project_id=p.id AND a.project_revision=p.revision
                  AND a.status='needs_attention')
  AND NOT EXISTS (SELECT 1 FROM stitch_job_events e WHERE e.job_id=j.id AND e.kind='timing_recovered')
  AND EXISTS (SELECT 1 FROM export_queue_control WHERE id=true AND NOT paused)
  AND NOT EXISTS (SELECT 1 FROM runtime_settings WHERE key='ml.paused' AND value='true'::jsonb)
  AND v.deleted_at IS NULL AND NOT v.ingest_open AND COALESCE(v.video_path,'')<>'' AND v.media<>'metadata'
  AND NOT COALESCE(v.automation_hold->'kinds' ?| ARRAY['all','transcribe','align_words'],false)
  AND NOT EXISTS (SELECT 1 FROM video_transcripts other WHERE other.video_id=v.id AND other.id<>t.id)
  AND NOT EXISTS (SELECT 1 FROM ml_jobs m WHERE m.video_id=v.id AND m.kind IN ('transcribe','align_words')
      AND m.status IN ('paused','cancelled'))
  AND NOT (j.id=ANY(sqlc.arg(cooling)::uuid[]))
ORDER BY j.updated_at DESC,j.id LIMIT 1 FOR UPDATE OF j,p,v,t SKIP LOCKED;

-- The caller has locked the current row and checked its new evidence. A
-- recheck is not itself a render. Only the next worker claim spends a try.
-- name: ResumeMeasuredPreflight :execrows
UPDATE stitch_jobs SET status='queued', progress_pct=0,progress_out_us=0,progress_speed=NULL,
    stage='',last_progress_at=NULL,started_at=NULL,finished_at=NULL,last_error=NULL,
    log_tail='',updated_at=now()
WHERE id=sqlc.arg(id) AND status='error' AND attempts BETWEEN 1 AND 4
  AND pid IS NULL AND locked_at IS NULL AND cancel_requested_at IS NULL
  AND COALESCE(file_path,'')='' AND COALESCE(hold_reason,'')='' AND depends_on IS NULL
  AND superseded_at IS NULL AND starts_with(last_error,'censor preflight:');

-- name: LockExportPassageSource :one
-- Serialize concurrent exports of one recording. Only machine transcripts
-- on closed, playable sources are eligible for automatic recognition.
SELECT v.id FROM videos v
WHERE v.id = sqlc.arg(video_id) AND v.deleted_at IS NULL AND NOT v.ingest_open
  AND COALESCE(v.video_path,'') <> '' AND v.media <> 'metadata'
  AND NOT COALESCE(v.automation_hold->'kinds' ?| ARRAY['all','transcribe','align_words'],false)
  AND (SELECT count(*) FROM video_transcripts t WHERE t.video_id=v.id) = 1
  AND EXISTS (SELECT 1 FROM video_transcripts t WHERE t.video_id=v.id AND t.source='whisper' AND t.analysis_ready)
  AND NOT EXISTS (SELECT 1 FROM ml_jobs m WHERE m.video_id=v.id
      AND m.kind IN ('transcribe','align_words') AND m.status IN ('paused','cancelled')
      AND m.transcript_hash=transcript_fingerprint(v.id))
  AND NOT EXISTS (SELECT 1 FROM runtime_settings WHERE key='ml.paused' AND value='true'::jsonb)
FOR UPDATE OF v;

-- name: ParkStitchExport :execrows
UPDATE stitch_jobs
SET status = 'queued',
    locked_at = NULL,
    locked_by = '',
    hold_reason = sqlc.arg(hold_reason),
    depends_on = sqlc.narg(depends_on),
    stage = 'held',
    updated_at = NOW()
WHERE stitch_jobs.id = sqlc.arg(id)
  AND status = 'processing'
  AND attempts < 4 AND cancel_requested_at IS NULL AND superseded_at IS NULL
  AND COALESCE(render_kind,'export') = 'export'
  AND COALESCE(hold_reason,'') = '' AND depends_on IS NULL
  AND (project_id IS NULL OR EXISTS (SELECT 1 FROM stitch_projects p
    WHERE p.id=stitch_jobs.project_id AND p.revision=stitch_jobs.project_revision
    AND (COALESCE(p.review_status,'') = '' OR (p.review_status='upload' AND p.upload_ready_revision=stitch_jobs.project_revision))))
  AND locked_by = sqlc.arg(locked_by);

-- Only current, unleased work can start or consume a shared transcript repair.
-- name: HeldExportsForTimingJob :many
SELECT j.id, j.censor_result, COALESCE(j.project_revision,0)::bigint AS project_revision, j.attempts,
       (SELECT count(*) FROM stitch_job_events e WHERE e.job_id=j.id AND e.kind='timing_next')::int AS prior_passages,
       COALESCE(j.document_snapshot #>> '{options,censor}', j.render_options ->> 'censor', '')::text AS censor_options
FROM stitch_jobs j LEFT JOIN stitch_projects p ON p.id = j.project_id
WHERE j.status = 'queued' AND j.depends_on = sqlc.arg(depends_on)
  AND j.cancel_requested_at IS NULL AND j.superseded_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM stitch_export_attempts a WHERE a.project_id=j.project_id AND
         a.project_revision=j.project_revision AND a.status='needs_attention')
  AND NOT EXISTS (
      SELECT 1 FROM ml_jobs m JOIN videos v ON v.id=m.video_id
      WHERE m.id=j.depends_on AND starts_with(m.prompt_version,'export-passage-v1:')
        AND (j.hold_reason <> 'Checking disputed source words' OR v.deleted_at IS NOT NULL OR v.ingest_open
          OR COALESCE(v.automation_hold->'kinds' ?| ARRAY['all','transcribe','align_words'],false))
  )
  AND j.locked_at IS NULL AND COALESCE(j.locked_by,'') = '' AND COALESCE(j.hold_reason,'') <> ''
  AND (j.project_id IS NULL OR (p.revision = j.project_revision
    AND (COALESCE(p.review_status,'') = '' OR (p.review_status = 'upload' AND p.upload_ready_revision = j.project_revision))))
ORDER BY j.id FOR UPDATE OF j;

-- name: ResolveHeldTimingExport :execrows
-- Only the original dependency may release its export. The next claim runs
-- the normal preflight again and spends a try only after source confirmation.
UPDATE stitch_jobs j SET
    status=CASE WHEN sqlc.arg(wake)::bool THEN 'queued'::export_status ELSE 'error'::export_status END,
    last_error=CASE WHEN sqlc.arg(wake)::bool THEN NULL ELSE sqlc.arg(reason)::text END,
    finished_at=CASE WHEN sqlc.arg(wake)::bool THEN NULL ELSE now() END,
    hold_reason='', depends_on=NULL, stage=CASE WHEN sqlc.arg(wake)::bool THEN '' ELSE 'preparing' END,
    censor_result=jsonb_set(COALESCE(j.censor_result,'{}'::jsonb),'{timing_resolution}',sqlc.arg(report)::jsonb),
    updated_at=now()
WHERE j.id=sqlc.arg(job_id) AND j.depends_on=sqlc.arg(dependency)
  AND j.status='queued' AND j.locked_at IS NULL AND COALESCE(j.locked_by,'')=''
  AND j.hold_reason='Checking disputed source words' AND j.cancel_requested_at IS NULL AND j.superseded_at IS NULL
  AND (NOT sqlc.arg(wake)::bool OR (
       j.attempts<5 AND NOT EXISTS (SELECT 1 FROM stitch_export_attempts a WHERE a.project_id=j.project_id
          AND a.project_revision=j.project_revision AND a.status='needs_attention')
       AND (j.project_id IS NULL OR EXISTS (SELECT 1 FROM stitch_projects p
          WHERE p.id=j.project_id AND p.revision=j.project_revision AND
          (COALESCE(p.review_status,'')='' OR (p.review_status='upload' AND p.upload_ready_revision=j.project_revision))))));

-- name: DetachStoppedTimingExports :exec
-- A revision that changed or was put on hold must not follow the finished
-- worker back into the render queue.
UPDATE stitch_jobs SET depends_on=NULL, hold_reason='Source timing repair stopped. Review source and project revision.',updated_at=now()
WHERE status='queued' AND depends_on=sqlc.arg(dependency) AND hold_reason='Checking disputed source words'
  AND cancel_requested_at IS NULL AND superseded_at IS NULL AND locked_at IS NULL AND COALESCE(locked_by,'')='';

-- name: ChangeExportTimingDependency :execrows
UPDATE stitch_jobs SET depends_on = sqlc.narg(next_job), hold_reason = sqlc.arg(reason), updated_at = now()
WHERE id = sqlc.arg(id) AND status = 'queued' AND depends_on = sqlc.arg(prior_job)
  AND locked_at IS NULL AND COALESCE(locked_by,'') = '';

-- name: FindExportPassageRepair :one
SELECT m.id, m.status FROM ml_jobs m
WHERE m.video_id = sqlc.arg(video_id) AND m.kind = 'transcribe' AND m.repair_transcript
  AND starts_with(m.prompt_version, 'export-passage-v1:')
  AND m.range_start <= sqlc.arg(passage_start)::double precision AND m.range_end >= sqlc.arg(passage_end)::double precision
  AND (m.transcript_hash = sqlc.arg(transcript_hash) OR m.created_at >= (SELECT j.created_at FROM stitch_jobs j WHERE j.id = sqlc.arg(export_id))
       OR m.status IN ('queued','processing','retry_wait','waiting_assets','waiting_model','paused'))
ORDER BY m.created_at DESC LIMIT 1;

-- name: ResumeStitchExportsForJob :many
-- Drop a finished timing job's link. The export stays queued for a worker.
UPDATE stitch_jobs AS j
SET hold_reason = '',
    depends_on = NULL,
    stage = CASE WHEN j.stage = 'held' THEN '' ELSE COALESCE(j.stage, '') END,
    updated_at = NOW()
WHERE j.status = 'queued'
  AND j.depends_on = sqlc.arg(depends_on)
  AND j.cancel_requested_at IS NULL AND j.superseded_at IS NULL
  AND j.locked_at IS NULL AND COALESCE(j.locked_by,'') = ''
  AND (j.hold_reason='Checking disputed source words' OR EXISTS (
       SELECT 1 FROM ml_jobs m WHERE m.id=j.depends_on AND m.kind='align_words'))
  AND (j.project_id IS NULL OR EXISTS (SELECT 1 FROM stitch_projects p
    WHERE p.id=j.project_id AND p.revision=j.project_revision
    AND (COALESCE(p.review_status,'') = '' OR (p.review_status='upload' AND p.upload_ready_revision=j.project_revision))))
RETURNING j.id, j.hold_reason;

-- name: NoteStitchExportHoldFailure :exec
UPDATE stitch_jobs
SET hold_reason = sqlc.arg(hold_reason),
    depends_on = NULL,
    updated_at = NOW()
WHERE status = 'queued'
  AND depends_on = sqlc.arg(depends_on)
  AND btrim(COALESCE(hold_reason, '')) <> '';

-- name: SetStitchJobQueuePriority :exec
UPDATE stitch_jobs
SET priority = sqlc.arg(priority), updated_at = NOW()
WHERE id = sqlc.arg(id) AND status = 'queued';

-- name: StitchHeldExportReasons :many
SELECT id::text AS id, hold_reason, depends_on
FROM stitch_jobs
WHERE status = 'queued'
  AND btrim(COALESCE(hold_reason, '')) <> '';

-- name: StitchExportHoldInput :one
SELECT j.status::text AS status,
       COALESCE(j.hold_reason, '') AS hold_reason,
       j.depends_on,
       j.locked_at,
       COALESCE(j.locked_by, '') AS locked_by,
       COALESCE(j.project_revision, 0) AS project_revision,
       j.document_snapshot,
       CAST((p.id IS NOT NULL) AS boolean) AS has_project,
       COALESCE(p.revision, 0) AS current_revision,
       COALESCE(p.review_status, '') AS review_status,
       p.upload_ready_revision
FROM stitch_jobs j
LEFT JOIN stitch_projects p ON p.id = j.project_id
WHERE j.id = sqlc.arg(id);

-- name: ReleaseStitchExportHold :execrows
UPDATE stitch_jobs AS j
SET hold_reason = '',
    depends_on = NULL,
    stage = CASE WHEN j.stage = 'held' THEN '' ELSE COALESCE(j.stage, '') END,
    updated_at = NOW()
WHERE j.id = sqlc.arg(id)
  AND j.status = 'queued'
  AND j.locked_at IS NULL
  AND btrim(COALESCE(j.locked_by, '')) = ''
  AND btrim(COALESCE(j.hold_reason, '')) <> ''
  AND (
    j.project_id IS NULL
    OR EXISTS (
      SELECT 1 FROM stitch_projects p
      WHERE p.id = j.project_id
        AND p.revision = j.project_revision
        AND (
          COALESCE(p.review_status, '') = ''
          OR (p.review_status = 'upload' AND p.upload_ready_revision = j.project_revision)
        )
    )
  );

-- name: NoteStitchExportHoldReason :execrows
UPDATE stitch_jobs
SET hold_reason = sqlc.arg(hold_reason),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
  AND status = 'queued'
  AND locked_at IS NULL
  AND btrim(COALESCE(hold_reason, '')) <> '';

-- name: StitchQueuedClaimOrder :many
SELECT j.id::text AS id
FROM stitch_jobs j
WHERE j.status = 'queued'
ORDER BY j.priority ASC,
         j.queue_pos ASC NULLS LAST,
         CASE WHEN COALESCE(j.render_kind, 'export') = 'export' THEN 0 ELSE 1 END,
         CASE WHEN j.is_short THEN 0 ELSE 1 END,
         j.created_at ASC,
         j.id ASC;
