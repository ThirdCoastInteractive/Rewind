-- name: StitchProjectRenderedThumbnail :one
SELECT t.id, t.rev
FROM stitch_projects p
JOIN stitch_thumbnails t ON t.id = p.thumbnail_id
WHERE p.id = sqlc.arg(id) AND t.status = 'rendered';

-- name: ApproveStitchReviewCover :one
WITH cover AS MATERIALIZED (
    SELECT t.id, t.rev
    FROM stitch_thumbnails t
    WHERE t.id = sqlc.arg(thumbnail_id)
      AND t.project_id = sqlc.arg(project_id)
      AND t.rev = sqlc.arg(thumbnail_revision)
      AND t.status = 'rendered'
    FOR SHARE
), approved AS (
    UPDATE stitch_projects p
    SET thumbnail_ready_id = cover.id, thumbnail_ready_rev = cover.rev
    FROM cover
    WHERE p.id = sqlc.arg(project_id)
      AND p.thumbnail_id = cover.id
      AND p.review_status = 'upload'
      AND p.revision = sqlc.arg(project_revision)
      AND p.upload_ready_revision = p.revision
      AND p.archived_at IS NULL
      AND COALESCE(p.youtube_video_id, '') = ''
      AND NOT EXISTS (
          SELECT 1 FROM youtube_uploads yu
          WHERE yu.project_id = p.id AND yu.status = 'uploaded'
      )
      AND (p.thumbnail_ready_id, p.thumbnail_ready_rev) IS DISTINCT FROM (cover.id, cover.rev)
    RETURNING p.id
)
SELECT EXISTS (SELECT 1 FROM approved)
    OR EXISTS (
        SELECT 1
        FROM stitch_projects p
        JOIN cover ON cover.id = p.thumbnail_id
        WHERE p.id = sqlc.arg(project_id)
          AND p.review_status = 'upload'
          AND p.revision = sqlc.arg(project_revision)
          AND p.upload_ready_revision = p.revision
          AND p.archived_at IS NULL
          AND COALESCE(p.youtube_video_id, '') = ''
          AND NOT EXISTS (
              SELECT 1 FROM youtube_uploads yu
              WHERE yu.project_id = p.id AND yu.status = 'uploaded'
          )
          AND (p.thumbnail_ready_id, p.thumbnail_ready_rev) = (cover.id, cover.rev)
    ) AS accepted;

-- name: GetStitchReviewState :one
SELECT p.id,
       p.title,
       p.created_by, p.created_by_agent,
       CASE
           WHEN p.review_status = 'upload' AND p.revision IS DISTINCT FROM p.upload_ready_revision THEN ''
           ELSE p.review_status
       END::text AS review_status,
       p.review_note,
       p.review_note_version,
       p.review_response,
       p.review_response_revision,
       p.revision,
       p.review_marks,
       CASE WHEN p.archived_at IS NOT NULL THEN true ELSE false END AS archived,
       CASE
           WHEN COALESCE(p.youtube_video_id, '') <> ''
             OR EXISTS (
                 SELECT 1 FROM youtube_uploads yu
                 WHERE yu.project_id = p.id AND yu.status = 'uploaded'
             )
           THEN true
           ELSE false
       END AS uploaded,
       CASE
           WHEN p.created_by = sqlc.arg(user_id)
             OR EXISTS (
                 SELECT 1 FROM stitch_project_grants g
                 WHERE g.project_id = p.id
                   AND g.user_id = sqlc.arg(user_id)
                   AND g.role = 'editor'
             )
           THEN true
           ELSE false
       END AS can_mark
FROM stitch_projects p
WHERE p.id = sqlc.arg(id);

-- name: SetStitchReviewStatus :execrows
UPDATE stitch_projects
SET review_status = sqlc.arg(review_status),
    review_marked_at = CASE
        WHEN sqlc.arg(review_status) = 'review' THEN now()
        WHEN sqlc.arg(review_status) = '' THEN NULL
        ELSE review_marked_at
    END,
    review_marked_by = CASE
        WHEN sqlc.arg(review_status) = 'review' THEN sqlc.arg(actor_id)
        WHEN sqlc.arg(review_status) = '' THEN NULL
        ELSE review_marked_by
    END,
    upload_ready_at = CASE
        WHEN sqlc.arg(review_status) = 'upload' THEN now()
        ELSE upload_ready_at
    END,
    upload_ready_by = CASE
        WHEN sqlc.arg(review_status) = 'upload' THEN sqlc.arg(actor_id)
        ELSE upload_ready_by
    END,
    upload_ready_revision = CASE
        WHEN sqlc.arg(review_status) = 'upload' THEN revision
        ELSE NULL
    END,
    thumbnail_ready_id = CASE
        WHEN sqlc.arg(review_status) = 'upload' THEN thumbnail_id
        ELSE thumbnail_ready_id
    END,
    thumbnail_ready_rev = CASE
        WHEN sqlc.arg(review_status) = 'upload' THEN (
            SELECT t.rev FROM stitch_thumbnails t
            WHERE t.id = stitch_projects.thumbnail_id AND t.status = 'rendered'
        )
        ELSE thumbnail_ready_rev
    END
WHERE stitch_projects.id = sqlc.arg(id)
  AND (
      review_status = sqlc.arg(expected_status)
      OR (
          sqlc.arg(expected_status) = ''
          AND review_status = 'upload'
          AND revision IS DISTINCT FROM upload_ready_revision
      )
  )
  AND archived_at IS NULL
  AND COALESCE(youtube_video_id, '') = ''
  AND NOT EXISTS (
      SELECT 1 FROM youtube_uploads yu
      WHERE yu.project_id = stitch_projects.id AND yu.status = 'uploaded'
  );

-- name: WithdrawOwnStitchReview :one
UPDATE stitch_projects p
SET review_status = '', review_marked_at = NULL, review_marked_by = NULL
WHERE p.id = sqlc.arg(id)
  AND p.review_status = 'review'
  AND p.review_marked_by = sqlc.arg(actor_id)
  AND (p.created_by = sqlc.arg(actor_id) OR EXISTS (
      SELECT 1 FROM stitch_project_grants g
      WHERE g.project_id = p.id AND g.user_id = sqlc.arg(actor_id) AND g.role = 'editor'
  ))
  AND p.archived_at IS NULL
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (SELECT 1 FROM youtube_uploads yu WHERE yu.project_id = p.id AND yu.status = 'uploaded')
  AND NOT EXISTS (SELECT 1 FROM calendar_items c WHERE c.project_id = p.id AND c.status IN ('scheduled', 'published'))
RETURNING p.title;

-- name: UnlockUploadedStitch :execrows
-- Returns an uploaded project to working. SetStitchReviewStatus refuses every
-- uploaded row, so this is a separate write. The YouTube id, upload rows,
-- review note, and calendar rows stay. A scheduled or published slot does not
-- block the write and is not moved.
UPDATE stitch_projects p
SET review_status = '',
    review_marked_at = NULL,
    review_marked_by = NULL,
    upload_ready_at = NULL,
    upload_ready_by = NULL,
    upload_ready_revision = NULL,
    thumbnail_ready_id = NULL,
    thumbnail_ready_rev = NULL
WHERE p.id = sqlc.arg(id)
  AND p.archived_at IS NULL
  AND p.review_status = sqlc.arg(expected_status)
  AND p.review_status IN ('review', 'upload')
  AND (
      p.review_status <> 'upload'
      OR p.revision IS NOT DISTINCT FROM p.upload_ready_revision
  )
  AND (
      COALESCE(p.youtube_video_id, '') <> ''
      OR EXISTS (
          SELECT 1 FROM youtube_uploads yu
          WHERE yu.project_id = p.id AND yu.status = 'uploaded'
      )
  );

-- name: SetStitchReviewNote :execrows
UPDATE stitch_projects p
SET review_note = sqlc.arg(review_note),
    review_note_version = p.review_note_version + 1,
    review_response = '',
    review_response_revision = NULL,
    review_status = sqlc.arg(next_status),
    review_marked_at = CASE WHEN sqlc.arg(next_status) = 'review' THEN now() ELSE NULL END,
    review_marked_by = CASE WHEN sqlc.arg(next_status) = 'review' THEN sqlc.arg(actor_id)::uuid ELSE NULL END,
    upload_ready_revision = NULL,
    thumbnail_ready_id = NULL,
    thumbnail_ready_rev = NULL
WHERE p.id = sqlc.arg(id)
  AND p.review_status = sqlc.arg(expected_status)
  AND p.review_note_version = sqlc.arg(expected_note_version)
  AND p.archived_at IS NULL
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (SELECT 1 FROM youtube_uploads yu WHERE yu.project_id = p.id AND yu.status = 'uploaded')
  AND (p.review_status <> 'upload' OR (
      p.revision = p.upload_ready_revision
      AND NOT EXISTS (SELECT 1 FROM calendar_items c WHERE c.project_id = p.id AND c.status <> 'failed')
  ));

-- name: ResubmitStitchReviewWithResponse :execrows
UPDATE stitch_projects p
SET review_status = 'review',
    review_marked_at = CASE WHEN p.review_status = 'review' THEN p.review_marked_at ELSE now() END,
    review_marked_by = CASE WHEN p.review_status = 'review' THEN p.review_marked_by ELSE sqlc.arg(actor_id)::uuid END,
    upload_ready_revision = NULL,
    thumbnail_ready_id = NULL,
    thumbnail_ready_rev = NULL,
    review_response = sqlc.arg(response),
    review_response_revision = p.revision
WHERE p.id = sqlc.arg(id)
  AND p.review_note_version = sqlc.arg(expected_note_version)
  AND p.revision = sqlc.arg(expected_revision)
  AND p.review_note <> ''
  AND (p.review_status IN ('', 'review') OR (
      p.review_status = 'upload' AND p.revision IS DISTINCT FROM p.upload_ready_revision
  ))
  AND p.archived_at IS NULL
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (SELECT 1 FROM youtube_uploads yu WHERE yu.project_id = p.id AND yu.status = 'uploaded')
  AND (p.created_by = sqlc.arg(actor_id) OR EXISTS (
      SELECT 1 FROM stitch_project_grants g
      WHERE g.project_id = p.id AND g.user_id = sqlc.arg(actor_id) AND g.role = 'editor'
  ));

-- name: DropApprovedStitchReview :execrows
-- Archives an approved project. A planned hold is released before this runs.
-- A scheduled or published calendar item still blocks the write.
UPDATE stitch_projects p
SET archived_at = now(),
    review_status = 'dropped',
    review_note = sqlc.arg(review_note),
    review_note_version = p.review_note_version + 1,
    review_response = '',
    review_response_revision = NULL,
    review_marked_at = NULL,
    review_marked_by = NULL,
    upload_ready_at = NULL,
    upload_ready_by = NULL,
    upload_ready_revision = NULL,
    thumbnail_ready_id = NULL,
    thumbnail_ready_rev = NULL
WHERE p.id = sqlc.arg(id)
  AND p.review_status = 'upload'
  AND p.revision = p.upload_ready_revision
  AND p.archived_at IS NULL
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (
      SELECT 1 FROM youtube_uploads yu
      WHERE yu.project_id = p.id AND yu.status = 'uploaded'
  )
  AND NOT EXISTS (
      SELECT 1 FROM calendar_items c
      WHERE c.project_id = p.id AND c.status <> 'failed'
  );

-- name: DropStitchReview :execrows
UPDATE stitch_projects p
SET archived_at = now(),
    review_status = 'dropped',
    review_note = sqlc.arg(review_note),
    review_note_version = p.review_note_version + 1,
    review_response = '',
    review_response_revision = NULL,
    review_marked_at = NULL,
    review_marked_by = NULL,
    upload_ready_at = NULL,
    upload_ready_by = NULL,
    upload_ready_revision = NULL,
    thumbnail_ready_id = NULL,
    thumbnail_ready_rev = NULL
WHERE p.id = sqlc.arg(id)
  AND p.review_status = 'review'
  AND p.archived_at IS NULL
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (
      SELECT 1 FROM youtube_uploads yu
      WHERE yu.project_id = p.id AND yu.status = 'uploaded'
  )
  AND NOT EXISTS (
      SELECT 1 FROM calendar_items c
      WHERE c.project_id = p.id AND c.status <> 'failed'
  );

-- name: SetStitchReviewMarks :execrows
UPDATE stitch_projects
SET review_marks = sqlc.arg(review_marks)::jsonb
WHERE id = sqlc.arg(id)
  AND review_status = 'review'
  AND archived_at IS NULL;

-- name: ListStitchReviewGallery :many
WITH bumpers AS (
    SELECT stitch_bumper_videos() AS video_id
)
SELECT p.id,
       p.title,
       COALESCE(p.description, '') AS description,
       p.tags,
       p.youtube_chapters,
       COALESCE(p.youtube_playlist, '') AS youtube_playlist,
       p.review_note,
       p.review_note_version,
       p.review_response,
       p.review_response_revision,
       p.review_marks,
       p.revision,
       u.user_name AS created_by_name,
       p.review_status,
       p.review_marked_at,
       p.upload_ready_at,
       CASE
           WHEN COALESCE(p.document->>'height', '') ~ '^[0-9]+$'
            AND COALESCE(p.document->>'width', '') ~ '^[0-9]+$'
            AND (p.document->>'height')::int > (p.document->>'width')::int
            AND (p.document->>'width')::int > 0
           THEN true
           ELSE false
       END AS portrait,
       (
           SELECT j.id
           FROM stitch_jobs j
           WHERE j.project_id = p.id
             AND j.status = 'ready'
             AND COALESCE(j.render_kind, 'export') = 'export'
             AND j.superseded_at IS NULL
             AND j.file_deleted_at IS NULL
             AND j.file_path <> ''
             AND COALESCE(j.project_revision, 0) = p.revision
           ORDER BY j.created_at DESC, j.id DESC
           LIMIT 1
       ) AS export_id,
       COALESCE((
           SELECT cr.name
           FROM (
               SELECT (elem->>'video_id')::uuid AS video_id
               FROM jsonb_array_elements(
                   CASE
                       WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments'
                       ELSE '[]'::jsonb
                   END
               ) AS elem
               WHERE COALESCE(elem->>'type', '') IN ('', 'video', 'clip')
                 AND elem->>'video_id' ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
                 AND COALESCE((elem->>'duration_us')::bigint, 0) > 0
                 AND NOT EXISTS (
                     SELECT 1 FROM bumpers b
                     WHERE b.video_id = (elem->>'video_id')::uuid
                 )
               GROUP BY 1
               ORDER BY SUM(COALESCE((elem->>'duration_us')::bigint, 0)) DESC, 1
               LIMIT 1
           ) AS picked
           JOIN effective_video_shows e ON e.video_id = picked.video_id
           JOIN creators cr ON cr.id = e.show_creator_id
           ORDER BY e.created_at NULLS LAST, cr.id
           LIMIT 1
       ), '')::text AS show_name,
       COALESCE(thumb.id::text, '')::text AS thumbnail_id,
       CASE
           WHEN thumb.status = 'rendered' THEN '/stitch/thumbnails/' || thumb.id::text || '/preview.jpg'
           ELSE ''
       END AS thumbnail_url,
       (
           p.review_status = 'review'
           AND p.upload_ready_revision IS NOT NULL
           AND p.revision IS NOT DISTINCT FROM p.upload_ready_revision
       )::boolean AS cover_check
FROM stitch_projects p
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_thumbnails thumb ON thumb.id = p.thumbnail_id
WHERE p.archived_at IS NULL
  AND (
      p.review_status = 'review'
      OR (p.review_status = 'upload' AND p.revision = p.upload_ready_revision)
  )
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (
      SELECT 1 FROM youtube_uploads yu
      WHERE yu.project_id = p.id AND yu.status = 'uploaded'
  )
ORDER BY CASE p.review_status WHEN 'review' THEN 0 ELSE 1 END,
         COALESCE(p.review_marked_at, p.upload_ready_at, p.updated_at) DESC,
         p.id
LIMIT 500;

-- name: ListWaitingTimingProjects :many
SELECT p.id, p.revision
FROM stitch_projects p
WHERE p.archived_at IS NULL AND p.editor_enabled AND p.review_status = 'review'
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (SELECT 1 FROM youtube_uploads yu WHERE yu.project_id=p.id AND yu.status='uploaded')
ORDER BY p.review_marked_at DESC NULLS LAST, p.id;

-- name: GetStitchReviewPreview :one
SELECT p.created_by,
       p.revision,
       CASE WHEN p.editor_enabled THEN true ELSE false END AS editor_enabled,
       p.document
FROM stitch_projects p
WHERE p.id = sqlc.arg(id)
  AND p.revision = sqlc.arg(revision)
  AND p.archived_at IS NULL
  AND p.review_status = 'review'
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (
      SELECT 1 FROM youtube_uploads yu
      WHERE yu.project_id = p.id AND yu.status = 'uploaded'
  );

-- name: StitchProjectIsScheduled :one
SELECT EXISTS (
    SELECT 1 FROM calendar_items c
    WHERE c.project_id = sqlc.arg(id)
      AND c.status <> 'failed'
) AS scheduled;

-- name: StitchProjectHasCommittedSlot :one
-- planned is a Rewind hold. scheduled and published are a YouTube appointment.
SELECT EXISTS (
    SELECT 1 FROM calendar_items c
    WHERE c.project_id = sqlc.arg(id)
      AND c.status IN ('scheduled', 'published')
) AS committed;

-- name: ReleasePlannedStitchCalendar :exec
-- Drops planned holds for one project and reopens series fills that pointed at them.
-- scheduled and published rows are not matched.
WITH dropped AS (
    DELETE FROM calendar_items AS c
    WHERE c.project_id = sqlc.arg(id)
      AND c.status = 'planned'
    RETURNING c.id
)
UPDATE series_occurrences AS o
SET state = 'open',
    project_id = NULL,
    calendar_item_id = NULL,
    version = o.version + 1
WHERE o.state = 'filled'
  AND o.calendar_item_id IN (SELECT dropped.id FROM dropped);

-- name: CountStitchReviewApproved :one
-- A project counts only with a live primary source or a ready export file.
WITH candidates AS MATERIALIZED (
    SELECT p.id, p.revision
    FROM stitch_projects p
    WHERE p.archived_at IS NULL
      AND p.review_status = 'upload'
      AND p.revision = p.upload_ready_revision
      AND COALESCE(p.youtube_video_id, '') = ''
      AND NOT EXISTS (
          SELECT 1 FROM youtube_uploads yu
          WHERE yu.project_id = p.id AND yu.status = 'uploaded'
      )
), source_ids AS MATERIALIZED (
    SELECT COALESCE(array_agg(id), ARRAY[]::uuid[]) AS ids
    FROM candidates
), sources AS MATERIALIZED (
    SELECT v.project_id, v.video_id
    FROM source_ids
    CROSS JOIN LATERAL stitch_primary_videos(source_ids.ids) AS v(project_id, video_id)
)
SELECT count(*)::int
FROM candidates c
WHERE EXISTS (
        SELECT 1
        FROM sources s
        JOIN videos vid ON vid.id = s.video_id AND vid.deleted_at IS NULL
        WHERE s.project_id = c.id
      )
   OR EXISTS (
        SELECT 1
        FROM stitch_jobs j
        WHERE j.project_id = c.id
          AND j.status = 'ready'
          AND COALESCE(j.render_kind, 'export') = 'export'
          AND j.superseded_at IS NULL
          AND j.file_deleted_at IS NULL
          AND j.file_path <> ''
      );

-- name: ListStitchReviewApproved :many
-- Approved cuts still waiting to be posted. The page sorts and filters this
-- set. The keep rule matches the count, including a ready export from an
-- older revision. The limit keeps one bad backlog from rendering every thumbnail at once.
WITH candidates AS MATERIALIZED (
    SELECT p.id,
           p.revision,
           COALESCE(p.upload_ready_at, p.updated_at) AS approved_at
    FROM stitch_projects p
    WHERE p.archived_at IS NULL
      AND p.review_status = 'upload'
      AND p.revision = p.upload_ready_revision
      AND COALESCE(p.youtube_video_id, '') = ''
      AND NOT EXISTS (
          SELECT 1 FROM youtube_uploads yu
          WHERE yu.project_id = p.id AND yu.status = 'uploaded'
      )
), source_ids AS MATERIALIZED (
    SELECT COALESCE(array_agg(id), ARRAY[]::uuid[]) AS ids
    FROM candidates
), sources AS MATERIALIZED (
    SELECT v.project_id, v.video_id
    FROM source_ids
    CROSS JOIN LATERAL stitch_primary_videos(source_ids.ids) AS v(project_id, video_id)
), kept AS MATERIALIZED (
    SELECT c.id, c.approved_at
    FROM candidates c
    WHERE EXISTS (
            SELECT 1
            FROM sources s
            JOIN videos vid ON vid.id = s.video_id AND vid.deleted_at IS NULL
            WHERE s.project_id = c.id
          )
       OR EXISTS (
            SELECT 1
            FROM stitch_jobs j
            WHERE j.project_id = c.id
              AND j.status = 'ready'
              AND COALESCE(j.render_kind, 'export') = 'export'
              AND j.superseded_at IS NULL
              AND j.file_deleted_at IS NULL
              AND j.file_path <> ''
          )
    ORDER BY c.approved_at DESC, c.id
    LIMIT 1000
)
SELECT p.id,
       p.title,
       COALESCE(p.youtube_playlist, '') AS youtube_playlist,
       u.user_name AS created_by_name,
       k.approved_at,
       CASE
           WHEN COALESCE(p.document->>'height', '') ~ '^[0-9]+$'
            AND COALESCE(p.document->>'width', '') ~ '^[0-9]+$'
            AND (p.document->>'height')::int > (p.document->>'width')::int
            AND (p.document->>'width')::int > 0
           THEN true
           ELSE false
       END AS portrait,
       COALESCE((
           SELECT MAX(
               CASE WHEN COALESCE(elem->>'start_us', '0') ~ '^[0-9]+$' THEN (elem->>'start_us')::bigint ELSE 0 END
               + CASE WHEN COALESCE(elem->>'duration_us', '0') ~ '^[0-9]+$' THEN (elem->>'duration_us')::bigint ELSE 0 END
           )
           FROM jsonb_array_elements(
               CASE
                   WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments'
                   ELSE '[]'::jsonb
               END
           ) AS elem
       ), 0)::bigint AS duration_us,
       CASE
           WHEN thumb.status = 'rendered' AND thumb.asset_id IS NOT NULL
           THEN '/stitch/thumbnails/' || thumb.id::text || '.jpg?rev=' || thumb.rev::text
           ELSE ''
       END AS thumbnail_url,
       EXISTS (
           SELECT 1 FROM calendar_items cal
           WHERE cal.project_id = p.id AND cal.status <> 'failed'
       ) AS scheduled,
       COALESCE(show.name, '')::text AS show_name,
       (
           SELECT j.id
           FROM stitch_jobs j
           WHERE j.project_id = p.id
             AND j.status = 'ready'
             AND COALESCE(j.render_kind, 'export') = 'export'
             AND j.superseded_at IS NULL
             AND j.file_deleted_at IS NULL
             AND j.file_path <> ''
           ORDER BY (COALESCE(j.project_revision, 0) = p.revision) DESC, j.created_at DESC, j.id DESC
           LIMIT 1
       ) AS export_id
FROM kept k
JOIN stitch_projects p ON p.id = k.id
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_thumbnails thumb ON thumb.id = p.thumbnail_id
LEFT JOIN LATERAL (
    SELECT s.video_id
    FROM sources s
    WHERE s.project_id = p.id
    LIMIT 1
) source ON true
LEFT JOIN LATERAL (
    SELECT cr.name
    FROM effective_video_shows e
    JOIN creators cr ON cr.id = e.show_creator_id
    WHERE e.video_id = source.video_id
    ORDER BY e.created_at NULLS LAST, cr.id
    LIMIT 1
) show ON true
ORDER BY k.approved_at DESC, p.id;

-- name: CountStitchReviewWaiting :one
-- A project counts only with a live primary source or a ready export file.
WITH candidates AS MATERIALIZED (
    SELECT p.id, p.revision
    FROM stitch_projects p
    WHERE p.archived_at IS NULL
      AND p.review_status = 'review'
      AND COALESCE(p.youtube_video_id, '') = ''
      AND NOT EXISTS (
          SELECT 1 FROM youtube_uploads yu
          WHERE yu.project_id = p.id AND yu.status = 'uploaded'
      )
), source_ids AS MATERIALIZED (
    SELECT COALESCE(array_agg(id), ARRAY[]::uuid[]) AS ids
    FROM candidates
), sources AS MATERIALIZED (
    SELECT v.project_id, v.video_id
    FROM source_ids
    CROSS JOIN LATERAL stitch_primary_videos(source_ids.ids) AS v(project_id, video_id)
)
SELECT count(*)::int
FROM candidates c
WHERE EXISTS (
        SELECT 1
        FROM sources s
        JOIN videos vid ON vid.id = s.video_id AND vid.deleted_at IS NULL
        WHERE s.project_id = c.id
      )
   OR EXISTS (
        SELECT 1
        FROM stitch_jobs j
        WHERE j.project_id = c.id
          AND j.status = 'ready'
          AND COALESCE(j.render_kind, 'export') = 'export'
          AND j.superseded_at IS NULL
          AND j.file_deleted_at IS NULL
          AND j.file_path <> ''
      );

-- name: ListStitchReviewWaiting :many
-- Waiting cuts for the review gallery and the one-at-a-time queue.
-- The limit matches the approved gallery so a card click can still open that cut.
-- Dead rows are dropped before that limit so they cannot take a slot.
WITH candidates AS MATERIALIZED (
    SELECT p.id,
           p.revision,
           COALESCE(p.review_marked_at, p.upload_ready_at, p.updated_at) AS queue_time
    FROM stitch_projects p
    WHERE p.archived_at IS NULL
      AND p.review_status = 'review'
      AND COALESCE(p.youtube_video_id, '') = ''
      AND NOT EXISTS (
          SELECT 1 FROM youtube_uploads yu
          WHERE yu.project_id = p.id AND yu.status = 'uploaded'
      )
), source_ids AS MATERIALIZED (
    SELECT COALESCE(array_agg(id), ARRAY[]::uuid[]) AS ids
    FROM candidates
), sources AS MATERIALIZED (
    SELECT v.project_id, v.video_id
    FROM source_ids
    CROSS JOIN LATERAL stitch_primary_videos(source_ids.ids) AS v(project_id, video_id)
), kept AS MATERIALIZED (
    SELECT c.id, c.queue_time
    FROM candidates c
    WHERE EXISTS (
            SELECT 1
            FROM sources s
            JOIN videos vid ON vid.id = s.video_id AND vid.deleted_at IS NULL
            WHERE s.project_id = c.id
          )
       OR EXISTS (
            SELECT 1
            FROM stitch_jobs j
            WHERE j.project_id = c.id
              AND j.status = 'ready'
              AND COALESCE(j.render_kind, 'export') = 'export'
              AND j.superseded_at IS NULL
              AND j.file_deleted_at IS NULL
              AND j.file_path <> ''
              AND COALESCE(j.project_revision, 0) = c.revision
          )
    ORDER BY c.queue_time DESC, c.id
    LIMIT 1000
)
SELECT p.id,
       p.title,
       p.revision,
       p.review_note_version,
       CASE WHEN thumb.status = 'rendered' THEN thumb.id END::uuid AS rendered_id,
       CASE WHEN thumb.status = 'rendered' THEN thumb.rev ELSE 0 END::int AS rendered_rev,
       COALESCE(p.youtube_playlist, '') AS youtube_playlist,
       u.user_name AS created_by_name,
       k.queue_time,
       CASE
           WHEN COALESCE(p.document->>'height', '') ~ '^[0-9]+$'
            AND COALESCE(p.document->>'width', '') ~ '^[0-9]+$'
            AND (p.document->>'height')::int > (p.document->>'width')::int
            AND (p.document->>'width')::int > 0
           THEN true
           ELSE false
       END AS portrait,
       COALESCE((
           SELECT MAX(
               CASE WHEN COALESCE(elem->>'start_us', '0') ~ '^[0-9]+$' THEN (elem->>'start_us')::bigint ELSE 0 END
               + CASE WHEN COALESCE(elem->>'duration_us', '0') ~ '^[0-9]+$' THEN (elem->>'duration_us')::bigint ELSE 0 END
           )
           FROM jsonb_array_elements(
               CASE
                   WHEN jsonb_typeof(p.document->'segments') = 'array' THEN p.document->'segments'
                   ELSE '[]'::jsonb
               END
           ) AS elem
       ), 0)::bigint AS duration_us,
       CASE
           WHEN thumb.status = 'rendered' AND thumb.asset_id IS NOT NULL
           THEN '/stitch/thumbnails/' || thumb.id::text || '.jpg?rev=' || thumb.rev::text
           ELSE ''
       END AS thumbnail_url,
       EXISTS (
           SELECT 1 FROM calendar_items cal
           WHERE cal.project_id = p.id AND cal.status <> 'failed'
       ) AS scheduled,
       COALESCE(show.name, '')::text AS show_name
FROM kept k
JOIN stitch_projects p ON p.id = k.id
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_thumbnails thumb ON thumb.id = p.thumbnail_id
LEFT JOIN LATERAL (
    SELECT s.video_id
    FROM sources s
    WHERE s.project_id = p.id
    LIMIT 1
) source ON true
LEFT JOIN LATERAL (
    SELECT cr.name
    FROM effective_video_shows e
    JOIN creators cr ON cr.id = e.show_creator_id
    WHERE e.video_id = source.video_id
    ORDER BY e.created_at NULLS LAST, cr.id
    LIMIT 1
) show ON true
ORDER BY k.queue_time DESC, p.id;

-- name: GetStitchReviewItem :one
SELECT p.id, p.title, COALESCE(p.description, '') AS description,
       p.tags, p.youtube_chapters, COALESCE(p.youtube_playlist, '') AS youtube_playlist,
       p.review_note, p.review_response, p.review_response_revision, p.review_marks,
       p.revision, p.review_marked_at, u.user_name AS created_by_name,
       p.editor_enabled,
       (
           SELECT j.id
           FROM stitch_jobs j
           WHERE j.project_id = p.id
             AND j.status = 'ready'
             AND COALESCE(j.render_kind, 'export') = 'export'
             AND j.superseded_at IS NULL
             AND j.file_deleted_at IS NULL
             AND j.file_path <> ''
             AND COALESCE(j.project_revision, 0) = p.revision
             -- Older files can contain cue-length tones or baked caption drift.
             -- A completed excerpt is not a preview of the full current sequence.
             AND COALESCE(j.render_options->>'scope', 'all') = 'all'
             AND COALESCE(j.range_start_us, 0) = 0
             AND COALESCE(j.range_end_us, 0) = 0
             AND (NOT p.editor_enabled OR j.censor_result->>'timing_version' = 'whisper-words-v4'
                  OR (COALESCE(j.censor_result->>'words_flagged', '0') = '0'
                      AND COALESCE(p.document->'captions', 'null'::jsonb) IN ('null'::jsonb, '[]'::jsonb)))
           ORDER BY j.created_at DESC, j.id DESC
           LIMIT 1
       ) AS export_id,
       CASE WHEN thumb.status = 'rendered' AND thumb.asset_id IS NOT NULL
            THEN '/stitch/thumbnails/' || thumb.id::text || '.jpg?rev=' || thumb.rev::text
            ELSE ''
       END AS thumbnail_url,
       (p.upload_ready_revision IS NOT NULL AND p.revision = p.upload_ready_revision)::boolean AS cover_check
FROM stitch_projects p
JOIN users u ON u.id = p.created_by
LEFT JOIN stitch_thumbnails thumb ON thumb.id = p.thumbnail_id
WHERE p.id = sqlc.arg(id)
  AND p.archived_at IS NULL
  AND p.review_status = 'review'
  AND COALESCE(p.youtube_video_id, '') = ''
  AND NOT EXISTS (
      SELECT 1 FROM youtube_uploads yu
      WHERE yu.project_id = p.id AND yu.status = 'uploaded'
  );

-- ListApprovedYouTubeHolds loads in-flight and unconfirmed uploads for the approved page.
-- name: ListApprovedYouTubeHolds :many
SELECT project_id, export_kind, export_id, status, youtube_video_id, updated_at,
       (reconcile_authorized_at IS NOT NULL AND reconcile_consumed_at IS NULL)::boolean AS reconcile_open
FROM youtube_uploads
WHERE project_id = ANY(sqlc.arg(project_ids)::uuid[])
  AND status IN ('uploading', 'unknown', 'uploaded');

-- ListApprovedSourceSpans loads the source video and ranges stored for each project.
-- name: ListApprovedSourceSpans :many
SELECT c.project_id, c.video_id, COALESCE(v.title, '')::text AS video_title, c.coverage::text AS coverage
FROM stitch_source_coverage c
LEFT JOIN videos v ON v.id = c.video_id
WHERE c.project_id = ANY(sqlc.arg(project_ids)::uuid[])
ORDER BY c.project_id, v.title, c.video_id;

-- ListApprovedCalendarTimes loads the Rewind calendar time for each project.
-- name: ListApprovedCalendarTimes :many
SELECT project_id, publish_at
FROM calendar_items
WHERE project_id = ANY(sqlc.arg(project_ids)::uuid[])
  AND status <> 'failed'
  AND publish_at IS NOT NULL
ORDER BY project_id, publish_at;
