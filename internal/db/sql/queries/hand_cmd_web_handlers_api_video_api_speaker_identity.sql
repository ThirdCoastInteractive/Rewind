-- Queries moved out of cmd/web/handlers/api/video_api/speaker_identity.go.
-- The SQL text matches the previous Go statement.

-- source: inline:saveSpeakerPersonIdentity
-- name: SpeakerIdentitySaveSpeakerPersonIdentity :one
SELECT EXISTS (
				SELECT 1 FROM people
				WHERE id = $1 AND hidden = false AND merged_into IS NULL
			);

-- source: inline:saveSpeakerPersonIdentity
-- name: SpeakerIdentitySaveSpeakerPersonIdentity2 :exec
INSERT INTO video_speaker_identities (
			video_id, source_fingerprint, turn_hash, speaker, display_name,
			person_id, wiki_tenant_id, wiki_tree, wiki_slug, actor_id, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10, NOW()
		)
		ON CONFLICT (video_id, source_fingerprint, turn_hash, speaker) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			person_id = EXCLUDED.person_id,
			wiki_tenant_id = EXCLUDED.wiki_tenant_id,
			wiki_tree = EXCLUDED.wiki_tree,
			wiki_slug = EXCLUDED.wiki_slug,
			actor_id = EXCLUDED.actor_id,
			updated_at = NOW();

-- source: inline:saveSpeakerPersonColor
-- name: SpeakerIdentitySaveSpeakerPersonColor :one
SELECT EXISTS (
			SELECT 1 FROM people
			WHERE id <> $1
			  AND lower(btrim(coalesce(color, ''))) = $2
		);

-- source: inline:saveSpeakerPersonColor
-- name: SpeakerIdentitySaveSpeakerPersonColor2 :execrows
UPDATE people SET color = $2 WHERE id = $1;
