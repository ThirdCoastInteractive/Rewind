-- name: RecordEditorialObservation :one
INSERT INTO editorial_observations(project_id, revision, actor, author_id, human, category, status, start_us, end_us, note, review_version)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id;

-- name: EditorialObservations :many
SELECT DISTINCT ON (o.category,o.start_us,o.end_us,o.human) o.*,
 (SELECT (e.result->'measurement')::jsonb FROM editorial_events e
  WHERE e.user_id=o.author_id AND e.actor=o.actor AND e.operation='record_validation_evidence'
    AND e.result->>'id'=o.id::text ORDER BY e.id DESC LIMIT 1)::jsonb AS measurement
FROM editorial_observations o
WHERE o.project_id=$1 AND o.revision=$2 AND (o.category IN ('framing','rendered_audio') OR o.review_version=$3)
ORDER BY o.category,o.start_us,o.end_us,o.human,o.id DESC;
