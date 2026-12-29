-- ListDismissedExactCreatorSuggestions returns persisted exact-set dismissals.
-- name: ListDismissedExactCreatorSuggestions :many
SELECT channel_key
FROM creator_suggestions
WHERE kind = 'exact'
  AND status = 'dismissed';

-- DismissExactCreatorSuggestion stores a dismissal for an exact channel set.
-- name: DismissExactCreatorSuggestion :one
INSERT INTO creator_suggestions (kind, creator_id, proposed_name, reason, evidence, status, channel_key)
VALUES ('exact', NULL, sqlc.arg(proposed_name), 'dismissed exact match', '', 'dismissed', sqlc.arg(channel_key))
ON CONFLICT (channel_key) DO UPDATE
SET status = 'dismissed', updated_at = NOW()
WHERE creator_suggestions.kind = 'exact'
RETURNING channel_key;
