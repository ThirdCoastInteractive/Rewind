-- Queries moved out of cmd/web/handlers/api/video_api/audio_analysis.go.
-- The SQL text matches the previous Go statement.

-- source: speakerIdentityPeopleQuery
-- name: SpeakerIdentityPeople :many
SELECT p.id::text, p.name, COALESCE(NULLIF(p.wiki_tree, ''), (SELECT tree FROM wiki_pages WHERE person_id = p.id ORDER BY tree, slug LIMIT 1), ''), COALESCE(NULLIF(p.wiki_slug, ''), (SELECT slug FROM wiki_pages WHERE person_id = p.id ORDER BY tree, slug LIMIT 1), ''), COALESCE(p.color, '')
		FROM people p
		WHERE p.hidden = false AND p.merged_into IS NULL
		ORDER BY (p.name IS NULL OR btrim(p.name) = '') ASC, lower(btrim(p.name)), p.id
		LIMIT 200;

-- source: speakerIdentityPersonByIDQuery
-- name: SpeakerIdentityPersonByID :one
SELECT p.id::text, p.name, COALESCE(NULLIF(p.wiki_tree, ''), (SELECT tree FROM wiki_pages WHERE person_id = p.id ORDER BY tree, slug LIMIT 1), ''), COALESCE(NULLIF(p.wiki_slug, ''), (SELECT slug FROM wiki_pages WHERE person_id = p.id ORDER BY tree, slug LIMIT 1), ''), COALESCE(p.color, '')
		FROM people p
		WHERE p.id = $1;

-- source: speakerPersonColorsQuery
-- name: SpeakerPersonColors :many
SELECT id::text, COALESCE(color, '')
		FROM people
		WHERE id = ANY($1::uuid[]);

-- source: inline:loadSpeechSentimentWindows
-- name: AudioAnalysisLoadSpeechSentimentWindows :many
WITH scored AS (
			SELECT start_ts, end_ts, sentiment,
			       row_number() OVER (ORDER BY start_ts) AS n,
			       count(*) OVER () AS total
			FROM speech_scores
			WHERE video_id = $1 AND sentiment IS NOT NULL AND end_ts > start_ts
		)
		SELECT start_ts, end_ts, sentiment, total
		FROM scored
		WHERE total <= $2::int
		   OR n = 1
		   OR n = total
		   OR (n % GREATEST(1, (total + $2::int - 1) / $2::int)) = 0
		ORDER BY start_ts;

-- source: inline:loadSpeakerIdentityPersonIDs
-- name: AudioAnalysisLoadSpeakerIdentityPersonIDs :many
SELECT speaker, person_id::text
		FROM video_speaker_identities
		WHERE video_id = $1
		  AND source_fingerprint = $2
		  AND turn_hash = $3
		  AND person_id IS NOT NULL;

-- source: inline:loadSpeakerVoiceProfile
-- name: AudioAnalysisLoadSpeakerVoiceProfile :one
SELECT p.eligibility, p.enabled,
		       COALESCE(stats.reference_count, 0)::int,
		       COALESCE(stats.pending_references, 0)::int,
		       COALESCE(stats.speech_seconds, 0)::float8
		FROM speaker_turns st
		JOIN videos v ON v.id = st.video_id
		JOIN video_speaker_identities i ON i.video_id = st.video_id
		    AND i.source_fingerprint = st.source_fingerprint
		    AND i.turn_hash = st.turn_hash
		    AND i.speaker = $2
		JOIN voice_profiles p ON p.tenant_id = COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid)
		    AND p.person_id = i.person_id
		LEFT JOIN LATERAL (
		    SELECT COUNT(DISTINCT r.id) FILTER (WHERE e.embedding_count > 0) AS reference_count,
		           COUNT(DISTINCT r.id) FILTER (WHERE e.embedding_count = 0) AS pending_references,
		           COALESCE(SUM(e.speech_seconds), 0) AS speech_seconds
		    FROM voice_profile_references r
		    JOIN videos seed ON seed.id = r.video_id
		    JOIN speaker_turns seed_turns ON seed_turns.video_id = r.video_id
		        AND seed_turns.source_fingerprint = r.source_fingerprint AND seed_turns.turn_hash = r.turn_hash
		    JOIN video_speaker_identities seed_identity ON seed_identity.video_id = r.video_id
		        AND seed_identity.source_fingerprint = r.source_fingerprint
		        AND seed_identity.turn_hash = r.turn_hash AND seed_identity.speaker = r.speaker
		        AND seed_identity.person_id = p.person_id
		    LEFT JOIN LATERAL (
		        SELECT COUNT(*) AS embedding_count, COALESCE(SUM(re.speech_seconds), 0) AS speech_seconds
		        FROM voice_reference_embeddings re
		        WHERE re.reference_id = r.id
		    ) e ON TRUE
		    WHERE r.profile_id = p.id
		      AND COALESCE(seed.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = p.tenant_id
		) stats ON TRUE
		WHERE st.video_id = $1;
