-- Disposable creator-management browser fixture. This intentionally refuses
-- to run outside the local test database, and only inserts/updates its own IDs.
DO $$
BEGIN
  IF current_database() <> 'rewind_test' THEN
    RAISE EXCEPTION 'creators browser fixture requires rewind_test, got %', current_database();
  END IF;
  IF to_regclass('public.channels') IS NULL THEN
    RAISE EXCEPTION 'creators browser fixture requires the migrated public.channels table';
  END IF;
END
$$;

-- Re-running this disposable fixture restores only its exact dismissal case.
UPDATE creator_suggestions
SET status = 'pending', updated_at = NOW()
WHERE kind = 'exact'
  AND channel_key = 'exact:20000000-0000-4000-8000-000000000001,20000000-0000-4000-8000-000000000002';

INSERT INTO channels (id, platform, identity_key, uploader, canonical_url, creator_id, updated_at)
VALUES
  ('10000000-0000-4000-8000-000000000001', 'youtube', '@fixturecreator', 'Fixture Creator', 'https://www.youtube.com/@fixturecreator', NULL, NOW()),
  ('10000000-0000-4000-8000-000000000002', 'twitter', '@fixturecreator', ' Fixture Creator ', 'https://x.com/fixturecreator', NULL, NOW()),
  ('10000000-0000-4000-8000-000000000003', 'rumble', '@otherfixture', 'Other Fixture', 'https://rumble.com/c/otherfixture', NULL, NOW()),
  ('10000000-0000-4000-8000-000000000004', 'kick', '@fixture.creator', 'Fixture.Creator', 'https://kick.com/fixture.creator', NULL, NOW())
ON CONFLICT (id) DO UPDATE SET
  platform = EXCLUDED.platform,
  identity_key = EXCLUDED.identity_key,
  uploader = EXCLUDED.uploader,
  canonical_url = EXCLUDED.canonical_url,
  creator_id = NULL,
  updated_at = NOW();

-- Two exact cross-platform handles provide an independent dismissal fixture.
-- Remaining rows have unique names so the pager has >50 entries without
-- creating a large transitive suggestion set.
INSERT INTO channels (id, platform, identity_key, uploader, canonical_url, creator_id, updated_at)
SELECT
  ('20000000-0000-4000-8000-' || lpad(n::text, 12, '0'))::uuid,
  CASE WHEN n = 2 THEN 'rumble' ELSE 'youtube' END,
  '@pagingfixture' || CASE WHEN n <= 2 THEN '' ELSE lpad(n::text, 3, '0') END,
  CASE WHEN n <= 2 THEN 'Paging Fixture' ELSE 'Paging Fixture ' || lpad(n::text, 3, '0') END,
  CASE WHEN n = 2 THEN 'https://rumble.com/c/pagingfixture'
       ELSE 'https://www.youtube.com/@pagingfixture' || CASE WHEN n <= 2 THEN '' ELSE lpad(n::text, 3, '0') END END,
  NULL,
  NOW()
FROM generate_series(1, 54) AS n
ON CONFLICT (id) DO UPDATE SET
  platform = EXCLUDED.platform,
  identity_key = EXCLUDED.identity_key,
  uploader = EXCLUDED.uploader,
  canonical_url = EXCLUDED.canonical_url,
  creator_id = NULL,
  updated_at = NOW();
