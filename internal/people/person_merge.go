package people

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ErrPersonMergeSelf = errors.New("cannot merge a person into itself")
var ErrPersonMergeChanged = errors.New("person changed after merge preview")

// MergePersonSnapshot identifies the exact source or keeper revision confirmed by the user.
type MergePersonSnapshot struct {
	ID       string
	Name     string
	Revision int32
}

// PersonMergeResult describes an auditable, non-destructive identity merge.
// The source person and its wiki history remain stored; Deleted is always false.
type PersonMergeResult struct {
	FromID, IntoID                                                            string
	AliasCount, ShowCount, IdentityCount, FaceAssignmentCount, ReferenceCount int64
	AffectedVideos                                                            int64
	ArchivedWikiPages                                                         int64
	ProfileConflicts, ReferenceConflicts, MatchConflicts, ProposalConflicts   int64
	CampaignConflicts                                                         int64
	Snapshots                                                                 []MergePersonSnapshot
	Archived, Deleted, DryRun                                                 bool
}

// MergePeople folds fromID into intoID. Both people are locked in UUID order;
// aliases, shows, confirmed identities, face assignments and voice evidence
// move in one transaction. The source person remains as a merged_into redirect.
func (s *Store) MergePeople(ctx context.Context, fromID, intoID string, dryRun bool) (PersonMergeResult, error) {
	return s.MergePeopleBatch(ctx, []string{fromID}, intoID, dryRun)
}

// MaxBatchMergePeople is the maximum number of source and keeper IDs in one merge.
const MaxBatchMergePeople = 100

// MergePeopleBatch merges the selected source people into one keeper atomically.
// Every selected row is revalidated while locked before any evidence is moved.
func (s *Store) MergePeopleBatch(ctx context.Context, fromIDs []string, intoID string, dryRun bool) (PersonMergeResult, error) {
	return s.MergePeopleBatchInTenant(ctx, fromIDs, intoID, dryRun, "")
}

// MergePeopleBatchInTenant previews current appearances in tenantID and then
// atomically merges the globally stored identity records selected by the caller.
func (s *Store) MergePeopleBatchInTenant(ctx context.Context, fromIDs []string, intoID string, dryRun bool, tenantID string) (PersonMergeResult, error) {
	return s.MergePeopleBatchConfirm(ctx, fromIDs, intoID, dryRun, tenantID, nil)
}

// MergePeopleBatchConfirm optionally verifies the exact source and keeper revisions shown in the preview.
func (s *Store) MergePeopleBatchConfirm(ctx context.Context, fromIDs []string, intoID string, dryRun bool, tenantID string, expected []MergePersonSnapshot) (PersonMergeResult, error) {
	fromUUIDs, intoUUID, err := normalizeMergeBatchIDs(fromIDs, intoID)
	if err != nil {
		return PersonMergeResult{}, err
	}
	pool := s.pool()
	if pool == nil {
		return PersonMergeResult{}, ErrDatabaseUnavailable
	}
	result := PersonMergeResult{IntoID: intoUUID.String(), Archived: true, Deleted: false, DryRun: dryRun}
	if strings.TrimSpace(tenantID) == "" {
		tenantID = "00000000-0000-0000-0000-000000000000"
	}
	if len(fromUUIDs) == 1 {
		result.FromID = fromUUIDs[0].String()
	}
	if dryRun {
		tx, err := s.db.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
		if err != nil {
			return PersonMergeResult{}, err
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(74823191)`); err != nil {
			return PersonMergeResult{}, err
		}
		result.Snapshots, err = readMergePeopleBatch(ctx, tx, fromUUIDs, intoUUID, true, nil)
		if err != nil {
			return PersonMergeResult{}, err
		}
		result, err = countMergeBatchReferences(ctx, tx, fromUUIDs, intoUUID, result, tenantID)
		if err != nil {
			return PersonMergeResult{}, err
		}
		clearMergeConflictCounts(&result)
		for _, fromUUID := range fromUUIDs {
			one, err := countMergeReferences(ctx, tx, fromUUID, intoUUID, PersonMergeResult{})
			if err != nil {
				return PersonMergeResult{}, err
			}
			addMergeConflictCounts(&result, one)
			if err := mergeOnePersonTx(ctx, tx, fromUUID, intoUUID); err != nil {
				return PersonMergeResult{}, err
			}
		}
		if err := func() error {
			v, err := sqlcQueries(tx).CurrentMergeAppearancesArgs(ctx, []uuid.UUID{intoUUID}, tenantID)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&result.AffectedVideos, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return PersonMergeResult{}, err
		}
		return result, nil
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return PersonMergeResult{}, err
	}
	defer tx.Rollback(ctx)
	// Face correction/grouping uses the same transaction lock before changing
	// representative assignments, so those writes cannot race this merge.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(74823191)`); err != nil {
		return PersonMergeResult{}, err
	}
	result.Snapshots, err = readMergePeopleBatch(ctx, tx, fromUUIDs, intoUUID, true, expected)
	if err != nil {
		return PersonMergeResult{}, err
	}
	if result, err = countMergeBatchReferences(ctx, tx, fromUUIDs, intoUUID, result, tenantID); err != nil {
		return PersonMergeResult{}, err
	}
	clearMergeConflictCounts(&result)
	for _, fromUUID := range fromUUIDs {
		one, err := countMergeReferences(ctx, tx, fromUUID, intoUUID, PersonMergeResult{})
		if err != nil {
			return PersonMergeResult{}, err
		}
		addMergeConflictCounts(&result, one)
		if err := mergeOnePersonTx(ctx, tx, fromUUID, intoUUID); err != nil {
			return PersonMergeResult{}, err
		}
	}
	if err := func() error {
		v, err := sqlcQueries(tx).CurrentMergeAppearancesArgs(ctx, []uuid.UUID{intoUUID}, tenantID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&result.AffectedVideos, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return PersonMergeResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PersonMergeResult{}, err
	}
	return result, nil
}

func normalizeMergeBatchIDs(fromIDs []string, intoID string) ([]uuid.UUID, uuid.UUID, error) {
	if len(fromIDs) == 0 || len(fromIDs)+1 > MaxBatchMergePeople {
		return nil, uuid.Nil, fmt.Errorf("merge requires between 2 and %d people including the keeper", MaxBatchMergePeople)
	}
	into, err := parsePersonID(intoID)
	if err != nil {
		return nil, uuid.Nil, err
	}
	intoUUID := uuid.UUID(into.Bytes)
	seen := make(map[uuid.UUID]struct{}, len(fromIDs))
	fromUUIDs := make([]uuid.UUID, 0, len(fromIDs))
	for _, raw := range fromIDs {
		parsed, err := parsePersonID(raw)
		if err != nil {
			return nil, uuid.Nil, err
		}
		id := uuid.UUID(parsed.Bytes)
		if id == intoUUID {
			return nil, uuid.Nil, ErrPersonMergeSelf
		}
		if _, ok := seen[id]; ok {
			return nil, uuid.Nil, errors.New("duplicate source person")
		}
		seen[id] = struct{}{}
		fromUUIDs = append(fromUUIDs, id)
	}
	// A deterministic evidence-move order complements the ordered row locks.
	sort.Slice(fromUUIDs, func(i, j int) bool { return fromUUIDs[i].String() < fromUUIDs[j].String() })
	return fromUUIDs, intoUUID, nil
}

func mergeOnePersonTx(ctx context.Context, tx pgx.Tx, from, into uuid.UUID) error {
	if err := mergeAliases(ctx, tx, from, into); err != nil {
		return err
	}
	if err := mergeShows(ctx, tx, from, into); err != nil {
		return err
	}
	if err := mergeVoiceProfiles(ctx, tx, from, into); err != nil {
		return err
	}
	return mergePersonRows(ctx, tx, from, into)
}

func readMergePeopleBatch(ctx context.Context, tx pgx.Tx, sources []uuid.UUID, keeper uuid.UUID, lock bool, expected []MergePersonSnapshot) ([]MergePersonSnapshot, error) {
	ids := append(append([]uuid.UUID(nil), sources...), keeper)
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	sql := `SELECT id,merged_into,hidden,name,revision FROM people WHERE id=ANY($1::uuid[]) ORDER BY id`
	if lock {
		sql += ` FOR UPDATE`
	}
	rows, err := tx.Query(ctx, sql, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	merged := map[uuid.UUID]bool{}
	hidden := map[uuid.UUID]bool{}
	current := map[uuid.UUID]MergePersonSnapshot{}
	for rows.Next() {
		var id uuid.UUID
		var into *uuid.UUID
		var isHidden bool
		var snapshot MergePersonSnapshot
		if err := rows.Scan(&id, &into, &isHidden, &snapshot.Name, &snapshot.Revision); err != nil {
			return nil, err
		}
		merged[id], hidden[id] = into != nil, isHidden
		snapshot.ID = id.String()
		current[id] = snapshot
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(merged) != len(ids) {
		return nil, ErrUnknownPerson
	}
	for _, id := range ids {
		if merged[id] {
			return nil, errors.New("selected person has already been merged")
		}
		if hidden[id] {
			return nil, errors.New("cannot merge a hidden person")
		}
	}
	if expected != nil {
		if len(expected) != len(ids) {
			return nil, ErrPersonMergeChanged
		}
		confirmed := make(map[uuid.UUID]MergePersonSnapshot, len(expected))
		for _, snapshot := range expected {
			id, err := uuid.Parse(snapshot.ID)
			if err != nil {
				return nil, ErrPersonMergeChanged
			}
			if _, exists := confirmed[id]; exists {
				return nil, ErrPersonMergeChanged
			}
			confirmed[id] = snapshot
		}
		for _, id := range ids {
			before, ok := confirmed[id]
			now := current[id]
			if !ok || before.Revision != now.Revision || before.Name != now.Name {
				return nil, ErrPersonMergeChanged
			}
		}
	}
	snapshots := make([]MergePersonSnapshot, 0, len(ids))
	for _, id := range ids {
		snapshots = append(snapshots, current[id])
	}
	return snapshots, nil
}

func countMergeBatchReferences(ctx context.Context, tx pgx.Tx, sources []uuid.UUID, keeper uuid.UUID, out PersonMergeResult, tenantID string) (PersonMergeResult, error) {
	for _, from := range sources {
		var err error
		one, err := countMergeReferences(ctx, tx, from, keeper, PersonMergeResult{})
		if err != nil {
			return PersonMergeResult{}, err
		}
		out.AliasCount += one.AliasCount
		out.ShowCount += one.ShowCount
		out.IdentityCount += one.IdentityCount
		out.FaceAssignmentCount += one.FaceAssignmentCount
		out.ReferenceCount += one.ReferenceCount
		out.ArchivedWikiPages += one.ArchivedWikiPages
	}
	if strings.TrimSpace(tenantID) == "" {
		tenantID = "00000000-0000-0000-0000-000000000000"
	}
	return out, nil
}

func clearMergeConflictCounts(result *PersonMergeResult) {
	result.ProfileConflicts, result.ReferenceConflicts, result.MatchConflicts = 0, 0, 0
	result.ProposalConflicts, result.CampaignConflicts = 0, 0
}

func addMergeConflictCounts(dst *PersonMergeResult, src PersonMergeResult) {
	dst.ProfileConflicts += src.ProfileConflicts
	dst.ReferenceConflicts += src.ReferenceConflicts
	dst.MatchConflicts += src.MatchConflicts
	dst.ProposalConflicts += src.ProposalConflicts
	dst.CampaignConflicts += src.CampaignConflicts
}

func readMergePeople(ctx context.Context, tx pgx.Tx, from, into uuid.UUID, lock bool) error {
	sql := `SELECT id,merged_into,hidden FROM people WHERE id=ANY($1::uuid[]) ORDER BY id`
	if lock {
		sql += ` FOR UPDATE`
	}
	rows, err := tx.Query(ctx, sql, []uuid.UUID{from, into})
	if err != nil {
		return err
	}
	defer rows.Close()
	found := map[uuid.UUID]uuid.UUID{}
	hidden := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		var merged *uuid.UUID
		var isHidden bool
		if err := rows.Scan(&id, &merged, &isHidden); err != nil {
			return err
		}
		hidden[id] = isHidden
		if merged != nil {
			found[id] = *merged
		} else {
			found[id] = uuid.Nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(found) != 2 {
		return ErrUnknownPerson
	}
	if found[from] != uuid.Nil {
		return fmt.Errorf("source person already merged into %s", found[from])
	}
	if found[into] != uuid.Nil {
		return errors.New("target person is already merged")
	}
	if hidden[from] || hidden[into] {
		return errors.New("cannot merge a hidden person")
	}
	return nil
}

func countMergeReferences(ctx context.Context, tx pgx.Tx, from, into uuid.UUID, out PersonMergeResult) (PersonMergeResult, error) {
	queries := []struct {
		dst  *int64
		sql  string
		args []any
	}{
		{&out.AliasCount, `SELECT count(*) FROM person_aliases WHERE person_id=$1`, []any{from}},
		{&out.ShowCount, `SELECT count(*) FROM person_shows WHERE person_id=$1`, []any{from}},
		{&out.IdentityCount, `SELECT count(*) FROM video_speaker_identities WHERE person_id=$1`, []any{from}},
		{&out.FaceAssignmentCount, `SELECT (SELECT count(*) FROM face_observations WHERE person_id=$1)+(SELECT count(*) FROM face_corrections WHERE person_id=$1)`, []any{from}},
		{&out.ReferenceCount, `SELECT count(*) FROM voice_profile_references r JOIN voice_profiles p ON p.id=r.profile_id WHERE p.person_id=$1`, []any{from}},
		{&out.ArchivedWikiPages, `SELECT count(*) FROM wiki_pages WHERE person_id=$1 AND tree='creator' AND status<>'archived'`, []any{from}},
		{&out.ProfileConflicts, `SELECT count(*) FROM voice_profiles a JOIN voice_profiles b ON b.tenant_id=a.tenant_id AND b.person_id=$2 WHERE a.person_id=$1`, []any{from, into}},
		{&out.ReferenceConflicts, `SELECT count(*) FROM voice_profile_references a JOIN voice_profiles ap ON ap.id=a.profile_id JOIN voice_profiles bp ON bp.tenant_id=ap.tenant_id AND bp.person_id=$2 JOIN voice_profile_references b ON b.profile_id=bp.id AND b.video_id=a.video_id AND b.source_fingerprint=a.source_fingerprint AND b.turn_hash=a.turn_hash AND b.speaker=a.speaker AND b.sample_start_seconds=a.sample_start_seconds AND b.sample_end_seconds IS NOT DISTINCT FROM a.sample_end_seconds WHERE ap.person_id=$1`, []any{from, into}},
		{&out.MatchConflicts, `SELECT count(*) FROM voice_auto_matches a JOIN voice_profiles ap ON ap.id=a.profile_id JOIN voice_profiles bp ON bp.tenant_id=ap.tenant_id AND bp.person_id=$2 JOIN voice_auto_matches b ON b.profile_id=bp.id AND b.video_id=a.video_id AND b.source_fingerprint=a.source_fingerprint AND b.turn_hash=a.turn_hash AND b.speaker=a.speaker WHERE ap.person_id=$1`, []any{from, into}},
		{&out.ProposalConflicts, `SELECT count(*) FROM speaker_match_proposals a JOIN speaker_match_proposals b ON b.video_id=a.video_id AND b.source_fingerprint=a.source_fingerprint AND b.turn_hash=a.turn_hash AND b.speaker=a.speaker AND b.person_id=$2 WHERE a.person_id=$1`, []any{from, into}},
		{&out.CampaignConflicts, `SELECT count(*) FROM voice_campaigns a JOIN voice_campaigns b ON b.user_id=a.user_id AND b.show_id=a.show_id AND b.person_id=$2 AND b.state IN ('active','paused') WHERE a.person_id=$1 AND a.state IN ('active','paused')`, []any{from, into}},
	}
	for _, item := range queries {
		if err := tx.QueryRow(ctx, item.sql, item.args...).Scan(item.dst); err != nil {
			return PersonMergeResult{}, err
		}
	}
	return out, nil
}

func mergeAliases(ctx context.Context, tx pgx.Tx, from, into uuid.UUID) error {
	loser, err := loadAliases(ctx, tx, from)
	if err != nil {
		return err
	}
	keeper, err := loadAliases(ctx, tx, into)
	if err != nil {
		return err
	}
	var loserName string
	if err := func() error {
		v, err := sqlcQueries(tx).PersonMergeMergeAliasesArgs(ctx, from)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&loserName, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return err
	}
	for _, alias := range append(loser, Alias{Name: loserName}) {
		found := false
		for i := range keeper {
			if sameName(keeper[i].Name, alias.Name) {
				keeper[i].Offensive = keeper[i].Offensive || alias.Offensive
				found = true
				break
			}
		}
		if !found && NormalizeName(alias.Name) != "" {
			keeper = append(keeper, alias)
		}
	}
	return replaceAliases(ctx, tx, into, keeper)
}

func mergeShows(ctx context.Context, tx pgx.Tx, from, into uuid.UUID) error {
	err := sqlcQueries(tx).PersonMergeMergeShowsArgs(ctx, from, into)
	return err
}

func mergeVoiceProfiles(ctx context.Context, tx pgx.Tx, from, into uuid.UUID) error {
	rows, err := sqlcQueries(tx).PersonMergeMergeVoiceProfilesArgs(ctx, from, into)
	if err != nil {
		return err
	}
	type profilePair struct{ id, tenant, person uuid.UUID }
	var profiles []profilePair
	for _, sqlcRow := range rows {
		var p profilePair
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&p.id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&p.tenant, sqlcRow.TenantID); err != nil {
				return err
			}
			if err := sqlcAssign(&p.person, sqlcRow.PersonID); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
		profiles = append(profiles, p)
	}
	if err != nil {
		return err
	}
	targets := map[uuid.UUID]uuid.UUID{}
	for _, p := range profiles {
		if p.person == into {
			targets[p.tenant] = p.id
		}
	}
	var losing []profilePair
	for _, p := range profiles {
		if p.person == from {
			losing = append(losing, p)
		}
	}
	for _, source := range losing {
		target, exists := targets[source.tenant]
		if !exists {
			if err = sqlcQueries(tx).PersonMergeMergeVoiceProfiles2Args(ctx, source.id, into); err != nil {
				return err
			}
			continue
		}
		if _, err = tx.Exec(ctx, `UPDATE voice_profiles SET creator_id=COALESCE(creator_id,(SELECT creator_id FROM voice_profiles WHERE id=$2),NULL), updated_at=now() WHERE id=$1`, target, source.id); err != nil {
			return err
		}
		if err = mergeProfileReferences(ctx, tx, source.id, target); err != nil {
			return err
		}
		if err = mergeProfileMatches(ctx, tx, source.id, target); err != nil {
			return err
		}
		if err = sqlcQueries(tx).PersonMergeMergeVoiceProfiles4Args(ctx, source.id); err != nil {
			return err
		}
	}
	return nil
}

func mergeProfileReferences(ctx context.Context, tx pgx.Tx, source, target uuid.UUID) error {
	rows, err := sqlcQueries(tx).PersonMergeMergeProfileReferencesArgs(ctx, source)
	if err != nil {
		return err
	}
	type ref struct {
		id, video         uuid.UUID
		fp, hash, speaker string
		start             float64
		end               *float64
		spans             []byte
	}
	var refs []ref
	for _, sqlcRow := range rows {
		var r ref
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&r.id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&r.video, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&r.fp, sqlcRow.SourceFingerprint); err != nil {
				return err
			}
			if err := sqlcAssign(&r.hash, sqlcRow.TurnHash); err != nil {
				return err
			}
			if err := sqlcAssign(&r.speaker, sqlcRow.Speaker); err != nil {
				return err
			}
			if err := sqlcAssign(&r.start, sqlcRow.SampleStartSeconds); err != nil {
				return err
			}
			if err := sqlcAssign(&r.end, sqlcRow.SampleEndSeconds); err != nil {
				return err
			}
			if err := sqlcAssign(&r.spans, sqlcRow.SampleSpans); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
		refs = append(refs, r)
	}
	if err != nil {
		return err
	}
	for _, r := range refs {
		var existing uuid.UUID
		err := func() error {
			v, err := sqlcQueries(tx).PersonMergeMergeProfileReferences2Args(ctx, target, r.video, r.fp, r.hash, r.speaker, r.start, r.end)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&existing, v); err != nil {
				return err
			}
			return nil
		}()
		if errors.Is(err, pgx.ErrNoRows) {
			if err = sqlcQueries(tx).PersonMergeMergeProfileReferences3Args(ctx, r.id, target); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if err = sqlcQueries(tx).PersonMergeMergeProfileReferences4Args(ctx, existing, r.spans); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO voice_reference_embeddings(reference_id,model_fingerprint,embedding_index,vector_json,sample_count,speech_seconds,updated_at)
SELECT $2,model_fingerprint,embedding_index,vector_json,sample_count,speech_seconds,updated_at FROM voice_reference_embeddings WHERE reference_id=$1
ON CONFLICT(reference_id,model_fingerprint,embedding_index) DO UPDATE SET vector_json=EXCLUDED.vector_json,sample_count=EXCLUDED.sample_count,speech_seconds=EXCLUDED.speech_seconds,updated_at=EXCLUDED.updated_at
WHERE EXCLUDED.updated_at>voice_reference_embeddings.updated_at`, r.id, existing); err != nil {
			return err
		}
		if err = sqlcQueries(tx).PersonMergeMergeProfileReferences6Args(ctx, r.id); err != nil {
			return err
		}
	}
	return nil
}

func mergeProfileMatches(ctx context.Context, tx pgx.Tx, source, target uuid.UUID) error {
	if err := sqlcQueries(tx).PersonMergeMergeProfileMatchesArgs(ctx, target, source); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergeProfileMatches2Args(ctx, source, target); err != nil {
		return err
	}
	err := sqlcQueries(tx).PersonMergeMergeProfileMatches3Args(ctx, source, target)
	return err
}

func mergePersonRows(ctx context.Context, tx pgx.Tx, from, into uuid.UUID) error {
	// The losing home creator remains attached to the retained merged row; only
	// the representative face pointer is adopted when the target lacks one.
	if err := sqlcQueries(tx).PersonMergeMergePersonRowsArgs(ctx, from, into); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows2Args(ctx, from, into); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows3Args(ctx, from, into); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows4Args(ctx, from, into); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows5Args(ctx, from, into); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows6Args(ctx, from, into); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE voice_campaigns SET state='cancelled',last_error='Person merged into '||$2::text,updated_at=now() WHERE person_id=$1 AND state IN ('active','paused') AND EXISTS(SELECT 1 FROM voice_campaigns k WHERE k.person_id=$2 AND k.user_id=voice_campaigns.user_id AND k.show_id=voice_campaigns.show_id AND k.state IN ('active','paused'))`, from, into); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows8Args(ctx, from, into); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO speaker_match_rejections(video_id,source_fingerprint,turn_hash,speaker,person_id,actor_id,rejected_at) SELECT video_id,source_fingerprint,turn_hash,speaker,$2,actor_id,rejected_at FROM speaker_match_rejections WHERE person_id=$1 ON CONFLICT DO NOTHING`, from, into); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows10Args(ctx, from); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO speaker_match_proposals(video_id,source_fingerprint,turn_hash,speaker,person_id,person_name,score,runner_up_person_id,runner_up_name,runner_up_score,margin,speech_seconds,snippets,model_fingerprint,updated_at)
SELECT video_id,source_fingerprint,turn_hash,speaker,$2,(SELECT name FROM people WHERE id=$2),score,CASE WHEN runner_up_person_id=$1 OR runner_up_person_id=$2 THEN NULL ELSE runner_up_person_id END,CASE WHEN runner_up_person_id=$1 OR runner_up_person_id=$2 THEN '' ELSE runner_up_name END,CASE WHEN runner_up_person_id=$1 OR runner_up_person_id=$2 THEN NULL ELSE runner_up_score END,CASE WHEN runner_up_person_id=$1 OR runner_up_person_id=$2 THEN 0 ELSE margin END,speech_seconds,snippets,model_fingerprint,updated_at FROM speaker_match_proposals WHERE person_id=$1
ON CONFLICT(video_id,source_fingerprint,turn_hash,speaker,person_id) DO UPDATE SET person_name=EXCLUDED.person_name,score=EXCLUDED.score,runner_up_person_id=EXCLUDED.runner_up_person_id,runner_up_name=EXCLUDED.runner_up_name,runner_up_score=EXCLUDED.runner_up_score,margin=EXCLUDED.margin,speech_seconds=EXCLUDED.speech_seconds,snippets=EXCLUDED.snippets,model_fingerprint=EXCLUDED.model_fingerprint,updated_at=EXCLUDED.updated_at
WHERE EXCLUDED.score>speaker_match_proposals.score OR (EXCLUDED.score=speaker_match_proposals.score AND EXCLUDED.updated_at>speaker_match_proposals.updated_at)`, from, into); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows12Args(ctx, from); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows13Args(ctx, from, into); err != nil {
		return err
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows14Args(ctx, from, into); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `WITH pages AS (
 SELECT tenant_id,tree,slug,status FROM wiki_pages WHERE person_id=$1 AND tree='creator' AND status<>'archived' FOR UPDATE
)
UPDATE wiki_pages w SET status='archived',hidden=false,updated_at=now(),revision=revision+1,updated_by='system:person-merge'
FROM pages p WHERE w.tenant_id=p.tenant_id AND w.tree=p.tree AND w.slug=p.slug
RETURNING w.tenant_id,w.tree,w.slug,w.revision,w.title,w.body,p.status`, from)
	if err != nil {
		return err
	}
	type archivedPage struct {
		tenant, tree, slug, title, body string
		previousStatus                  string
		revision                        int32
	}
	var pages []archivedPage
	for rows.Next() {
		var p archivedPage
		if err := rows.Scan(&p.tenant, &p.tree, &p.slug, &p.revision, &p.title, &p.body, &p.previousStatus); err != nil {
			rows.Close()
			return err
		}
		pages = append(pages, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range pages {
		if err := sqlcQueries(tx).PersonMergeMergePersonRows16Args(ctx, p.tenant, p.tree, p.slug, p.revision, p.title, p.body, "Archived after person merge into "+into.String()+"; previous status: "+p.previousStatus); err != nil {
			return err
		}
	}
	if err := sqlcQueries(tx).PersonMergeMergePersonRows17Args(ctx, from, into); err != nil {
		return err
	}
	return nil
}
