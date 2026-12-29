-- Queries moved out of cmd/web/handlers/content/people_hub.go.
-- The SQL text matches the previous Go statement.

-- source: peopleDirectorySQL
-- name: PeopleDirectory :many
WITH selected AS MATERIALIZED (
 SELECT p.*,COALESCE((SELECT array_agg(pa.alias ORDER BY lower(pa.alias),pa.alias) FROM person_aliases pa WHERE pa.person_id=p.id AND NOT pa.offensive),'{}'::text[]) AS public_aliases FROM people p WHERE (($4='hidden' AND p.hidden) OR ($4<>'hidden' AND NOT p.hidden)) AND p.merged_into IS NULL
 AND (btrim(p.name)<>'' OR p.representative_id IS NULL OR EXISTS(
  SELECT 1 FROM face_observations current_face JOIN face_index_sets current_set ON current_set.id=current_face.set_id
  JOIN videos current_video ON current_video.id=current_set.video_id
  WHERE current_face.person_id=p.id AND current_set.active AND current_set.status='succeeded'
  AND current_face.eligible AND NOT current_face.dismissed AND current_video.deleted_at IS NULL
  AND COALESCE(current_video.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3 OFFSET 0))
 AND ($2::uuid IS NULL OR p.id=$2)
 AND ($4::text='' OR $4='hidden' OR ($4='unlinked' AND p.creator_id IS NULL AND NOT EXISTS(SELECT 1 FROM person_shows s WHERE s.person_id=p.id)) OR ($4='no_voiceprint' AND NOT EXISTS(SELECT 1 FROM voice_profiles vp WHERE vp.person_id=p.id AND vp.tenant_id=$3)) OR ($4='pending' AND (EXISTS(SELECT 1 FROM speaker_match_proposals smp JOIN videos rv ON rv.id=smp.video_id JOIN speaker_turns rst ON rst.video_id=smp.video_id AND rst.source_fingerprint=smp.source_fingerprint AND rst.turn_hash=smp.turn_hash WHERE smp.person_id=p.id AND COALESCE(rv.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3 AND rv.deleted_at IS NULL AND NOT EXISTS(SELECT 1 FROM video_speaker_identities i WHERE i.video_id=smp.video_id AND i.source_fingerprint=smp.source_fingerprint AND i.turn_hash=smp.turn_hash AND i.speaker=smp.speaker) AND NOT EXISTS(SELECT 1 FROM speaker_match_rejections r WHERE r.video_id=smp.video_id AND r.source_fingerprint=smp.source_fingerprint AND r.turn_hash=smp.turn_hash AND r.speaker=smp.speaker AND r.person_id=p.id)) OR EXISTS(SELECT 1 FROM voice_auto_matches m JOIN voice_profiles vp ON vp.id=m.profile_id JOIN videos rv ON rv.id=m.video_id JOIN speaker_turns rst ON rst.video_id=m.video_id AND rst.source_fingerprint=m.source_fingerprint AND rst.turn_hash=m.turn_hash WHERE vp.person_id=p.id AND vp.tenant_id=$3 AND COALESCE(rv.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3 AND rv.deleted_at IS NULL AND NOT EXISTS(SELECT 1 FROM speaker_match_proposals smp WHERE smp.video_id=m.video_id AND smp.source_fingerprint=m.source_fingerprint AND smp.turn_hash=m.turn_hash AND smp.speaker=m.speaker AND smp.person_id=p.id) AND NOT EXISTS(SELECT 1 FROM video_speaker_identities i WHERE i.video_id=m.video_id AND i.source_fingerprint=m.source_fingerprint AND i.turn_hash=m.turn_hash AND i.speaker=m.speaker) AND NOT EXISTS(SELECT 1 FROM speaker_match_rejections r WHERE r.video_id=m.video_id AND r.source_fingerprint=m.source_fingerprint AND r.turn_hash=m.turn_hash AND r.speaker=m.speaker AND r.person_id=p.id)))))
 AND ($1='' OR p.name ILIKE '%'||$1||'%' OR EXISTS(SELECT 1 FROM unnest(p.aliases) a WHERE a ILIKE '%'||$1||'%') OR EXISTS(SELECT 1 FROM person_shows ps JOIN creators sc ON sc.id=ps.show_creator_id WHERE ps.person_id=p.id AND sc.name ILIKE '%'||$1||'%') OR EXISTS(SELECT 1 FROM creators pc WHERE pc.id=p.creator_id AND pc.name ILIKE '%'||$1||'%'))
 ORDER BY lower(p.name),p.id
), candidate_reviews AS MATERIALIZED (
 SELECT p.person_id,p.video_id,p.source_fingerprint,p.turn_hash,p.speaker
 FROM speaker_match_proposals p JOIN selected chosen ON chosen.id=p.person_id JOIN videos v ON v.id=p.video_id
 JOIN speaker_turns st ON st.video_id=p.video_id AND st.source_fingerprint=p.source_fingerprint AND st.turn_hash=p.turn_hash
 WHERE COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3 AND v.deleted_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM video_speaker_identities i WHERE i.video_id=p.video_id AND i.source_fingerprint=p.source_fingerprint AND i.turn_hash=p.turn_hash AND i.speaker=p.speaker)
 AND NOT EXISTS(SELECT 1 FROM speaker_match_rejections r WHERE r.video_id=p.video_id AND r.source_fingerprint=p.source_fingerprint AND r.turn_hash=p.turn_hash AND r.speaker=p.speaker AND r.person_id=p.person_id)
 UNION ALL
 SELECT p.person_id,m.video_id,m.source_fingerprint,m.turn_hash,m.speaker
 FROM voice_auto_matches m JOIN voice_profiles p ON p.id=m.profile_id JOIN selected chosen ON chosen.id=p.person_id JOIN videos v ON v.id=m.video_id
 JOIN speaker_turns st ON st.video_id=m.video_id AND st.source_fingerprint=m.source_fingerprint AND st.turn_hash=m.turn_hash
 WHERE COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3 AND p.tenant_id=$3 AND v.deleted_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM speaker_match_proposals x WHERE x.video_id=m.video_id AND x.source_fingerprint=m.source_fingerprint AND x.turn_hash=m.turn_hash AND x.speaker=m.speaker AND x.person_id=p.person_id)
 AND NOT EXISTS(SELECT 1 FROM video_speaker_identities i WHERE i.video_id=m.video_id AND i.source_fingerprint=m.source_fingerprint AND i.turn_hash=m.turn_hash AND i.speaker=m.speaker)
 AND NOT EXISTS(SELECT 1 FROM speaker_match_rejections r WHERE r.video_id=m.video_id AND r.source_fingerprint=m.source_fingerprint AND r.turn_hash=m.turn_hash AND r.speaker=m.speaker AND r.person_id=p.person_id)
), review_counts AS MATERIALIZED (SELECT person_id,COUNT(*)::bigint AS n FROM candidate_reviews GROUP BY person_id), profiles AS MATERIALIZED (
 SELECT vp.* FROM voice_profiles vp JOIN selected p ON p.id=vp.person_id WHERE vp.tenant_id=$3
), refs AS MATERIALIZED (
 SELECT r.*,vp.person_id,
 (st.video_id IS NOT NULL AND i.person_id=vp.person_id AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=vp.tenant_id) IS TRUE AS current
 FROM profiles vp JOIN voice_profile_references r ON r.profile_id=vp.id JOIN videos v ON v.id=r.video_id
 LEFT JOIN speaker_turns st ON st.video_id=r.video_id AND st.source_fingerprint=r.source_fingerprint AND st.turn_hash=r.turn_hash
 LEFT JOIN video_speaker_identities i ON i.video_id=r.video_id AND i.source_fingerprint=r.source_fingerprint AND i.turn_hash=r.turn_hash AND i.speaker=r.speaker
), models AS MATERIALIZED (
 SELECT e.reference_id,e.model_fingerprint,bool_or(e.sample_count>=3 AND e.speech_seconds>=12) AS usable
 FROM voice_reference_embeddings e JOIN refs r ON r.id=e.reference_id GROUP BY e.reference_id,e.model_fingerprint
), reference_stats AS (
 SELECT r.person_id,COUNT(*) FILTER(WHERE r.current AND EXISTS(SELECT 1 FROM models m WHERE m.reference_id=r.id AND m.usable)) AS usable,
 COUNT(*) FILTER(WHERE r.current AND NOT EXISTS(SELECT 1 FROM models m WHERE m.reference_id=r.id AND m.usable)) AS pending,
 COUNT(*) FILTER(WHERE NOT r.current) AS stale FROM refs r GROUP BY r.person_id
), appearances AS MATERIALIZED (
 SELECT i.person_id,i.video_id,'manual' AS kind FROM video_speaker_identities i JOIN selected p ON p.id=i.person_id
 JOIN speaker_turns st ON st.video_id=i.video_id AND st.source_fingerprint=i.source_fingerprint AND st.turn_hash=i.turn_hash
 JOIN videos v ON v.id=i.video_id WHERE COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3
 UNION ALL
 SELECT vp.person_id,m.video_id,'voice' FROM profiles vp JOIN voice_auto_matches m ON m.profile_id=vp.id
 JOIN speaker_turns st ON st.video_id=m.video_id AND st.source_fingerprint=m.source_fingerprint AND st.turn_hash=m.turn_hash
 JOIN videos v ON v.id=m.video_id
 WHERE vp.enabled AND vp.eligibility IN ('public_figure','consented') AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3
 AND EXISTS(SELECT 1 FROM refs r JOIN models e ON e.reference_id=r.id WHERE r.profile_id=vp.id AND r.current AND e.usable AND e.model_fingerprint=m.model_fingerprint)
 AND NOT EXISTS(SELECT 1 FROM video_speaker_identities i WHERE i.video_id=m.video_id AND i.source_fingerprint=m.source_fingerprint AND i.turn_hash=m.turn_hash AND i.speaker=m.speaker)
 AND NOT EXISTS(SELECT 1 FROM speaker_match_rejections r WHERE r.video_id=m.video_id AND r.source_fingerprint=m.source_fingerprint AND r.turn_hash=m.turn_hash AND r.speaker=m.speaker AND r.person_id=vp.person_id)
 UNION ALL
 SELECT DISTINCT f.person_id,s.video_id,'face' FROM face_observations f
 JOIN face_index_sets s ON s.id=f.set_id AND s.active AND s.status='succeeded'
 JOIN videos v ON v.id=s.video_id
 JOIN selected p ON p.id=f.person_id
 WHERE f.eligible AND NOT f.dismissed AND f.person_id IS NOT NULL
 AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3
), appearance_stats AS (
 SELECT person_id,COUNT(DISTINCT video_id) AS total,COUNT(DISTINCT video_id) FILTER(WHERE kind='manual') AS manual,COUNT(DISTINCT video_id) FILTER(WHERE kind='voice') AS matched,array_agg(DISTINCT video_id::text ORDER BY video_id::text) AS video_ids FROM appearances GROUP BY person_id
)
SELECT p.id,p.name,p.public_aliases::text[],COALESCE(p.wiki_slug,''),p.creator_id,linked.name,h.show_creator_id,show.name,h.role,
 EXISTS(SELECT 1 FROM profiles vp WHERE vp.person_id=p.id),COALESCE((SELECT bool_or(enabled) FROM profiles vp WHERE vp.person_id=p.id),false)::bool,
COALESCE(r.usable,0),COALESCE(r.pending,0),COALESCE(r.stale,0),COALESCE(a.total,0),COALESCE(a.manual,0),COALESCE(a.matched,0),COALESCE(rc.n,0),p.hidden,COALESCE(a.video_ids,'{}'::text[])::text[],
EXISTS(SELECT 1 FROM face_observations pf JOIN face_index_sets ps ON ps.id=pf.set_id AND ps.active AND ps.status='succeeded' JOIN videos pv ON pv.id=ps.video_id WHERE pf.id=p.representative_id AND pf.person_id=p.id AND pf.eligible AND NOT pf.dismissed AND pv.deleted_at IS NULL AND COALESCE(pv.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$3 OFFSET 0)
FROM selected p LEFT JOIN creators linked ON linked.id=p.creator_id LEFT JOIN person_shows h ON h.person_id=p.id LEFT JOIN creators show ON show.id=h.show_creator_id LEFT JOIN review_counts rc ON rc.person_id=p.id
LEFT JOIN reference_stats r ON r.person_id=p.id LEFT JOIN appearance_stats a ON a.person_id=p.id
ORDER BY lower(p.name),p.id,lower(show.name),show.id;

-- source: personReferencesSQL
-- name: PersonReferences :many
SELECT r.id::text,r.video_id::text,v.title,r.speaker,p.enabled,p.eligibility,
 (st.video_id IS NOT NULL AND i.person_id=p.person_id) IS TRUE,
 COALESCE(e.usable,false),COALESCE(e.speech,0)::float8,st.turns
FROM voice_profiles p JOIN voice_profile_references r ON r.profile_id=p.id JOIN videos v ON v.id=r.video_id
LEFT JOIN speaker_turns st ON st.video_id=r.video_id AND st.source_fingerprint=r.source_fingerprint AND st.turn_hash=r.turn_hash
LEFT JOIN video_speaker_identities i ON i.video_id=r.video_id AND i.source_fingerprint=r.source_fingerprint AND i.turn_hash=r.turn_hash AND i.speaker=r.speaker
LEFT JOIN LATERAL(SELECT bool_or(sample_count>=3 AND speech_seconds>=12) AS usable,max(speech_seconds) AS speech FROM voice_reference_embeddings WHERE reference_id=r.id)e ON true
WHERE p.person_id=$1 AND p.tenant_id=$2 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
ORDER BY r.created_at DESC,r.id LIMIT 51 OFFSET $3;

-- source: personAppearancesSQL
-- name: PersonAppearances :many
WITH matches AS MATERIALIZED (
 SELECT i.video_id,i.speaker,'Manual' AS kind,0::float8 AS score,NULL::float8 AS start,''::text AS observation_id,''::text AS assignment FROM video_speaker_identities i
 JOIN speaker_turns st ON st.video_id=i.video_id AND st.source_fingerprint=i.source_fingerprint AND st.turn_hash=i.turn_hash
 JOIN videos v ON v.id=i.video_id
 WHERE i.person_id=$1 AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
 UNION ALL
 SELECT m.video_id,m.speaker,'Voice match',m.score,NULL::float8,'','' FROM voice_profiles p JOIN voice_auto_matches m ON m.profile_id=p.id
 JOIN speaker_turns st ON st.video_id=m.video_id AND st.source_fingerprint=m.source_fingerprint AND st.turn_hash=m.turn_hash JOIN videos v ON v.id=m.video_id
 WHERE p.person_id=$1 AND p.tenant_id=$2 AND p.enabled AND p.eligibility IN ('public_figure','consented') AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
 AND NOT EXISTS(SELECT 1 FROM video_speaker_identities i WHERE i.video_id=m.video_id AND i.source_fingerprint=m.source_fingerprint AND i.turn_hash=m.turn_hash AND i.speaker=m.speaker)
 AND NOT EXISTS(SELECT 1 FROM speaker_match_proposals x WHERE x.video_id=m.video_id AND x.source_fingerprint=m.source_fingerprint AND x.turn_hash=m.turn_hash AND x.speaker=m.speaker AND x.person_id=p.person_id)
 AND NOT EXISTS(SELECT 1 FROM speaker_match_rejections r WHERE r.video_id=m.video_id AND r.source_fingerprint=m.source_fingerprint AND r.turn_hash=m.turn_hash AND r.speaker=m.speaker AND r.person_id=p.person_id)
 AND EXISTS(SELECT 1 FROM voice_profile_references r JOIN videos seed ON seed.id=r.video_id JOIN speaker_turns rst ON rst.video_id=r.video_id AND rst.source_fingerprint=r.source_fingerprint AND rst.turn_hash=r.turn_hash JOIN video_speaker_identities ri ON ri.video_id=r.video_id AND ri.source_fingerprint=r.source_fingerprint AND ri.turn_hash=r.turn_hash AND ri.speaker=r.speaker AND ri.person_id=p.person_id JOIN voice_reference_embeddings e ON e.reference_id=r.id AND e.model_fingerprint=m.model_fingerprint AND e.sample_count>=3 AND e.speech_seconds>=12 WHERE r.profile_id=p.id AND COALESCE(seed.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2)
 UNION ALL
 SELECT s.video_id,'Face observation'::text,'Face',f.score,f.sample_ts,f.id::text,f.assignment
 FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id AND s.active AND s.status='succeeded' JOIN videos v ON v.id=s.video_id
 WHERE f.person_id=$1 AND f.eligible AND NOT f.dismissed AND v.deleted_at IS NULL
 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
), selected AS MATERIALIZED (
 SELECT v.id,v.title,v.created_at,v.duration_seconds FROM videos v WHERE EXISTS(SELECT 1 FROM matches m WHERE m.video_id=v.id) ORDER BY v.created_at DESC,v.id
), labels AS (
 SELECT m.video_id,jsonb_agg(jsonb_build_object('speaker',m.speaker,'kind',m.kind,'score',m.score,'start',m.start,'observation_id',m.observation_id,'assignment',m.assignment) ORDER BY m.kind,m.speaker,m.start) AS labels FROM matches m JOIN selected s ON s.id=m.video_id GROUP BY m.video_id
)
SELECT s.id::text,s.title,s.duration_seconds,l.labels FROM selected s JOIN labels l ON l.video_id=s.id ORDER BY s.created_at DESC,s.id;

-- source: inline:loadSimilarPersonCandidates
-- name: PeopleHubLoadSimilarPersonCandidates :many
SELECT DISTINCT s.model_id,s.video_id::text FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id WHERE f.person_id=$1 AND f.eligible AND NOT f.dismissed AND s.active AND s.status='succeeded' AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2 ORDER BY s.model_id;

-- source: inline:HandlePersonPage
-- name: PeopleHubHandlePersonPage :one
SELECT merged_into::text FROM people WHERE id=$1 AND merged_into IS NOT NULL;

-- source: inline:hydratePersonVideoTurns
-- name: PeopleHubHydratePersonVideoTurns :many
SELECT video_id::text,turns FROM speaker_turns WHERE video_id=ANY($1::uuid[]);

-- PeopleDirectoryPage is the directory list. It keeps the directory filters and the
-- appearance-count order, and it stops at the requested page. Assigned faces are
-- read once through the person index. The page does not collect voice-review rows
-- or the appearance video ids.
-- name: PeopleDirectoryPage :many
-- Seek past all frames for the previous pair in face_directory_person_set_idx.
-- A bitmap scan of every eligible observation otherwise reads the vector heap
-- whenever recently reassigned faces are not yet all-visible.
WITH RECURSIVE assigned_observations AS MATERIALIZED (
  (SELECT f.person_id, f.set_id
   FROM face_observations f
   WHERE f.person_id IS NOT NULL AND f.eligible AND NOT f.dismissed
   ORDER BY f.person_id, f.set_id LIMIT 1)
  UNION ALL
  SELECT next_pair.person_id, next_pair.set_id
  FROM assigned_observations prev
  CROSS JOIN LATERAL (
    SELECT f.person_id, f.set_id
    FROM face_observations f
    WHERE f.person_id IS NOT NULL AND f.eligible AND NOT f.dismissed
      AND (f.person_id, f.set_id) > (prev.person_id, prev.set_id)
    ORDER BY f.person_id, f.set_id LIMIT 1
  ) next_pair
),
assigned_faces AS MATERIALIZED (
  SELECT a.person_id, s.video_id
  FROM assigned_observations a
  JOIN face_index_sets s ON s.id = a.set_id AND s.active AND s.status = 'succeeded'
  JOIN videos v ON v.id = s.video_id AND v.deleted_at IS NULL
    AND COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(tenant_id)
),
selected AS MATERIALIZED (
  SELECT p.id, p.name, p.hidden
  FROM people p
  WHERE ((sqlc.arg(directory_filter) = 'hidden' AND p.hidden) OR (sqlc.arg(directory_filter) <> 'hidden' AND NOT p.hidden))
    AND p.merged_into IS NULL
    AND (
      btrim(p.name) <> ''
      OR p.representative_id IS NULL
      OR EXISTS (SELECT 1 FROM assigned_faces current_face WHERE current_face.person_id = p.id)
    )
    AND (
      sqlc.arg(directory_filter)::text = ''
      OR sqlc.arg(directory_filter) = 'hidden'
      OR (sqlc.arg(directory_filter) = 'unlinked' AND p.creator_id IS NULL AND NOT EXISTS (SELECT 1 FROM person_shows s WHERE s.person_id = p.id))
      OR (sqlc.arg(directory_filter) = 'no_voiceprint' AND NOT EXISTS (SELECT 1 FROM voice_profiles vp WHERE vp.person_id = p.id AND vp.tenant_id = sqlc.arg(tenant_id)))
      OR (sqlc.arg(directory_filter) = 'pending' AND (
        EXISTS (
          SELECT 1 FROM speaker_match_proposals smp
          JOIN videos rv ON rv.id = smp.video_id
          JOIN speaker_turns rst ON rst.video_id = smp.video_id AND rst.source_fingerprint = smp.source_fingerprint AND rst.turn_hash = smp.turn_hash
          WHERE smp.person_id = p.id
            AND COALESCE(rv.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(tenant_id)
            AND rv.deleted_at IS NULL
            AND NOT EXISTS (SELECT 1 FROM video_speaker_identities i WHERE i.video_id = smp.video_id AND i.source_fingerprint = smp.source_fingerprint AND i.turn_hash = smp.turn_hash AND i.speaker = smp.speaker)
            AND NOT EXISTS (SELECT 1 FROM speaker_match_rejections r WHERE r.video_id = smp.video_id AND r.source_fingerprint = smp.source_fingerprint AND r.turn_hash = smp.turn_hash AND r.speaker = smp.speaker AND r.person_id = p.id)
        )
        OR EXISTS (
          SELECT 1 FROM voice_auto_matches m
          JOIN voice_profiles vp ON vp.id = m.profile_id
          JOIN videos rv ON rv.id = m.video_id
          JOIN speaker_turns rst ON rst.video_id = m.video_id AND rst.source_fingerprint = m.source_fingerprint AND rst.turn_hash = m.turn_hash
          WHERE vp.person_id = p.id AND vp.tenant_id = sqlc.arg(tenant_id)
            AND COALESCE(rv.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(tenant_id)
            AND rv.deleted_at IS NULL
            AND NOT EXISTS (SELECT 1 FROM speaker_match_proposals smp WHERE smp.video_id = m.video_id AND smp.source_fingerprint = m.source_fingerprint AND smp.turn_hash = m.turn_hash AND smp.speaker = m.speaker AND smp.person_id = p.id)
            AND NOT EXISTS (SELECT 1 FROM video_speaker_identities i WHERE i.video_id = m.video_id AND i.source_fingerprint = m.source_fingerprint AND i.turn_hash = m.turn_hash AND i.speaker = m.speaker)
            AND NOT EXISTS (SELECT 1 FROM speaker_match_rejections r WHERE r.video_id = m.video_id AND r.source_fingerprint = m.source_fingerprint AND r.turn_hash = m.turn_hash AND r.speaker = m.speaker AND r.person_id = p.id)
        )
      ))
    )
    AND (
      sqlc.arg(query) = ''
      OR p.name ILIKE '%' || sqlc.arg(query) || '%'
      OR EXISTS (SELECT 1 FROM unnest(p.aliases) a WHERE a ILIKE '%' || sqlc.arg(query) || '%')
      OR EXISTS (SELECT 1 FROM person_shows ps JOIN creators sc ON sc.id = ps.show_creator_id WHERE ps.person_id = p.id AND sc.name ILIKE '%' || sqlc.arg(query) || '%')
      OR EXISTS (SELECT 1 FROM creators pc WHERE pc.id = p.creator_id AND pc.name ILIKE '%' || sqlc.arg(query) || '%')
    )
),
manual_videos AS (
  SELECT i.person_id, i.video_id
  FROM video_speaker_identities i
  JOIN selected p ON p.id = i.person_id
  JOIN speaker_turns st ON st.video_id = i.video_id AND st.source_fingerprint = i.source_fingerprint AND st.turn_hash = i.turn_hash
  JOIN videos v ON v.id = i.video_id
  WHERE COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(tenant_id)
),
voice_videos AS (
  SELECT vp.person_id, m.video_id
  FROM voice_profiles vp
  JOIN selected p ON p.id = vp.person_id
  JOIN voice_auto_matches m ON m.profile_id = vp.id
  JOIN speaker_turns st ON st.video_id = m.video_id AND st.source_fingerprint = m.source_fingerprint AND st.turn_hash = m.turn_hash
  JOIN videos v ON v.id = m.video_id
  WHERE vp.tenant_id = sqlc.arg(tenant_id)
    AND vp.enabled AND vp.eligibility IN ('public_figure', 'consented')
    AND COALESCE(v.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(tenant_id)
    AND EXISTS (
      SELECT 1
      FROM voice_profile_references r
      JOIN videos rv ON rv.id = r.video_id
      JOIN speaker_turns rst ON rst.video_id = r.video_id AND rst.source_fingerprint = r.source_fingerprint AND rst.turn_hash = r.turn_hash
      JOIN video_speaker_identities ri ON ri.video_id = r.video_id AND ri.source_fingerprint = r.source_fingerprint AND ri.turn_hash = r.turn_hash AND ri.speaker = r.speaker AND ri.person_id = vp.person_id
      JOIN voice_reference_embeddings e ON e.reference_id = r.id AND e.model_fingerprint = m.model_fingerprint AND e.sample_count >= 3 AND e.speech_seconds >= 12
      WHERE r.profile_id = vp.id
        AND COALESCE(rv.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = vp.tenant_id
    )
    AND NOT EXISTS (
      SELECT 1 FROM video_speaker_identities i
      WHERE i.video_id = m.video_id AND i.source_fingerprint = m.source_fingerprint AND i.turn_hash = m.turn_hash AND i.speaker = m.speaker
    )
    AND NOT EXISTS (
      SELECT 1 FROM speaker_match_rejections r
      WHERE r.video_id = m.video_id AND r.source_fingerprint = m.source_fingerprint AND r.turn_hash = m.turn_hash AND r.speaker = m.speaker AND r.person_id = vp.person_id
    )
),
face_videos AS (
  SELECT a.person_id, a.video_id
  FROM assigned_faces a
  JOIN selected p ON p.id = a.person_id
),
appearance_counts AS (
  SELECT person_id, count(*)::bigint AS total
  FROM (
    SELECT person_id, video_id FROM face_videos
    UNION
    SELECT person_id, video_id FROM manual_videos
    UNION
    SELECT person_id, video_id FROM voice_videos
  ) appearances
  GROUP BY person_id
)
SELECT p.id, p.name, p.hidden, COALESCE(c.total, 0)::bigint AS appearances
FROM selected p
LEFT JOIN appearance_counts c ON c.person_id = p.id
ORDER BY (btrim(p.name) <> '') DESC, COALESCE(c.total, 0) DESC, lower(p.name), p.id
LIMIT sqlc.arg(page_limit)::int OFFSET sqlc.arg(page_offset)::int;

-- PeopleDirectoryPortraits reports which of the visible people have a current
-- representative face. Callers pass at most one page of ids.
-- name: PeopleDirectoryPortraits :many
SELECT p.id,
  EXISTS (
    SELECT 1
    FROM face_observations pf
    JOIN face_index_sets ps ON ps.id = pf.set_id AND ps.active AND ps.status = 'succeeded'
    JOIN videos pv ON pv.id = ps.video_id
    WHERE pf.id = p.representative_id
      AND pf.person_id = p.id
      AND pf.eligible AND NOT pf.dismissed
      AND pv.deleted_at IS NULL
      AND COALESCE(pv.tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(tenant_id)
  ) AS portrait_available
FROM people p
WHERE p.id = ANY(sqlc.arg(person_ids)::uuid[])
LIMIT 101;
