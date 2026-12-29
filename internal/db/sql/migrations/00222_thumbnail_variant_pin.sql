-- +goose Up
-- A selected cover with an empty variant A pin keeps the asset that is current
-- at migration. Later edits of the document must not move this pin.
UPDATE stitch_projects AS p
SET variants = jsonb_set(
    CASE
        WHEN jsonb_typeof(p.variants) = 'object' THEN p.variants
        ELSE '{}'::jsonb
    END,
    '{A,thumbnail_asset_id}',
    to_jsonb(t.asset_id::text),
    true
)
FROM stitch_thumbnails AS t
WHERE t.id = p.thumbnail_id
  AND t.status = 'rendered'
  AND t.asset_id IS NOT NULL
  AND COALESCE(p.variants #>> '{A,thumbnail_asset_id}', '') = '';

-- +goose Down
-- Pins written here cannot be told apart from pins the editor saved.
-- Down leaves them in place.
SELECT 1;
