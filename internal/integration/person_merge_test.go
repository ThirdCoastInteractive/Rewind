//go:build integration

package integration

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
)

func TestPersonMergePreservesAliasesShowsAndWikiHistory(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	keeperID, sourceID, otherID := uuid.New(), uuid.New(), uuid.New()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO people(id,name,aliases,wiki_slug,wiki_tree) VALUES($1,'Keeper','{}','keeper','creator'),($2,'Former Name','{}','former-name','creator'),($3,'Other','{}','other','creator')`, keeperID, sourceID, otherID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO person_aliases(person_id,alias,offensive) VALUES($1,'shared alias',false),($2,'Shared Alias',true),($2,'Former Alias',false)`, keeperID, sourceID); err != nil {
		t.Fatal(err)
	}
	showID, _ := creatorFixture(t, dbc, "person-merge-show-"+uuid.NewString(), 0)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO person_shows(person_id,show_creator_id,role,starts_on,ends_on) VALUES($1,$3,'host','2020-01-01','2021-01-01'),($2,$3,'host','2019-01-01','2022-01-01')`, keeperID, sourceID, showID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO wiki_pages(tenant_id,tree,slug,title,body,person_id,revision,status) VALUES('00000000-0000-0000-0000-000000000000','creator','former-name','Former Name','Preserved notes',$1,1,'real')`, sourceID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO wiki_revisions(tenant_id,tree,slug,revision,title,body,summary,actor_kind,actor_id) VALUES('00000000-0000-0000-0000-000000000000','creator','former-name',1,'Former Name','Preserved notes','Created','system','fixture')`); err != nil {
		t.Fatal(err)
	}
	// Voice references with the same source and exact range collapse together;
	// separate enrollment ranges remain distinct and keep their spans.
	actor := insertCreatorTestUser(t, dbc)
	keeperCreator, _ := creatorFixture(t, dbc, "merge-voice-keeper-"+uuid.NewString(), 1)
	sourceCreator, sourceChannels := creatorFixture(t, dbc, "merge-voice-source-"+uuid.NewString(), 1)
	video := insertCreatorTestVideo(t, dbc, actor, sourceChannels[0], "merge voice fixture", 120, 1)
	tenant := uuid.Nil
	keeperProfile, sourceProfile := uuid.New(), uuid.New()
	for _, p := range []struct {
		id, creator, person uuid.UUID
		eligibility         string
		enabled             bool
	}{{keeperProfile, uuid.UUID(keeperCreator.Bytes), keeperID, "consented", false}, {sourceProfile, uuid.UUID(sourceCreator.Bytes), sourceID, "public_figure", true}} {
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO voice_profiles(id,tenant_id,creator_id,person_id,eligibility,enabled,actor_id) VALUES($1,$2,$3,$4,$5,$6,$7)`, p.id, tenant, p.creator, p.person, p.eligibility, p.enabled, actor); err != nil {
			t.Fatal(err)
		}
	}
	keeperRef, sourceRefA, sourceRefB := uuid.New(), uuid.New(), uuid.New()
	for _, ref := range []struct {
		id, profile uuid.UUID
		start, end  float64
		spans       string
	}{{keeperRef, keeperProfile, 0, 5, `[{"start":0,"end":3}]`}, {sourceRefA, sourceProfile, 0, 5, `[{"start":2,"end":5}]`}, {sourceRefB, sourceProfile, 5, 10, `[{"start":6,"end":9}]`}} {
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO voice_profile_references(id,profile_id,video_id,source_fingerprint,turn_hash,speaker,actor_id,sample_start_seconds,sample_end_seconds,sample_spans) VALUES($1,$2,$3,'fp','turn','speaker',$4,$5,$6,$7::jsonb)`, ref.id, ref.profile, video, actor, ref.start, ref.end, ref.spans); err != nil {
			t.Fatal(err)
		}
		vector, count, seconds, timestamp := `[0.1,0.2]`, 20, 30.0, `2024-01-01T00:00:00Z`
		if ref.id == sourceRefA {
			vector, count, seconds, timestamp = `[0.9,0.8]`, 2, 3.0, `2025-01-01T00:00:00Z`
		} else if ref.id == sourceRefB {
			vector, count, seconds, timestamp = `[0.5,0.4]`, 5, 6.0, `2023-01-01T00:00:00Z`
		}
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO voice_reference_embeddings(reference_id,model_fingerprint,embedding_index,vector_json,sample_count,speech_seconds,updated_at) VALUES($1,'model',0,$2::jsonb,$3,$4,$5)`, ref.id, vector, count, seconds, timestamp); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO speaker_match_proposals(video_id,source_fingerprint,turn_hash,speaker,person_id,person_name,score,runner_up_person_id,runner_up_name,runner_up_score,margin,speech_seconds,snippets,model_fingerprint) VALUES($1,'fp','proposal-turn','speaker_0',$2,'Former Name',0.86,$3,'Keeper',0.71,0.15,12,'[]'::jsonb,'model')`, video, sourceID, keeperID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO speaker_match_proposals(video_id,source_fingerprint,turn_hash,speaker,person_id,person_name,score,runner_up_person_id,runner_up_name,runner_up_score,margin,speech_seconds,snippets,model_fingerprint) VALUES
($1,'fp','proposal-other-source','speaker_1',$2,'Other',0.7,$3,'Former Name',0.6,0.1,12,'[]'::jsonb,'model'),
($1,'fp','proposal-other-keeper','speaker_2',$2,'Other',0.72,$4,'Keeper',0.58,0.14,12,'[]'::jsonb,'model')`, video, otherID, sourceID, keeperID); err != nil {
		t.Fatal(err)
	}
	store := people.NewStore(dbc)
	hiddenID := uuid.New()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO people(id,name,aliases,hidden) VALUES($1,'Hidden','{}',true)`, hiddenID); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]uuid.UUID{{hiddenID, keeperID}, {keeperID, hiddenID}} {
		if _, err := store.MergePeople(ctx, pair[0].String(), pair[1].String(), true); err == nil {
			t.Fatalf("hidden merge participant was accepted: %s -> %s", pair[0], pair[1])
		}
	}
	dry, err := store.MergePeople(ctx, sourceID.String(), keeperID.String(), true)
	if err != nil || !dry.DryRun || dry.Deleted || dry.AliasCount != 2 || dry.ShowCount != 1 || dry.ArchivedWikiPages != 1 {
		t.Fatalf("dry run = %+v, %v", dry, err)
	}
	beforeDry, err := personMergeFingerprint(ctx, dbc, sourceID, keeperID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MergePeople(ctx, sourceID.String(), keeperID.String(), true); err != nil {
		t.Fatal(err)
	}
	afterDry, err := personMergeFingerprint(ctx, dbc, sourceID, keeperID)
	if err != nil || beforeDry != afterDry {
		t.Fatalf("dry-run changed merge data: before=%s after=%s err=%v", beforeDry, afterDry, err)
	}
	var merged pgtype.UUID
	if err := dbc.Pool.QueryRow(ctx, `SELECT merged_into FROM people WHERE id=$1`, sourceID).Scan(&merged); err != nil || merged.Bytes != [16]byte{} {
		t.Fatalf("dry run changed source: %v, %v", merged, err)
	}
	// Force a failure after aliases, shows, and voice rows have been updated to
	// prove the transaction rolls the entire cross-table merge back.
	function := fmt.Sprintf(`CREATE FUNCTION person_merge_test_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF OLD.id='%s'::uuid AND NEW.merged_into IS NOT NULL THEN RAISE EXCEPTION 'forced merge rollback'; END IF; RETURN NEW; END $$`, sourceID)
	if _, err := dbc.Pool.Exec(ctx, function); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `CREATE TRIGGER person_merge_test_fail BEFORE UPDATE ON people FOR EACH ROW EXECUTE FUNCTION person_merge_test_fail()`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MergePeople(ctx, sourceID.String(), keeperID.String(), false); err == nil {
		t.Fatal("forced merge failure unexpectedly succeeded")
	}
	rollbackState, err := personMergeFingerprint(ctx, dbc, sourceID, keeperID)
	if err != nil || rollbackState != beforeDry {
		t.Fatalf("failed merge was not rolled back: before=%s after=%s err=%v", beforeDry, rollbackState, err)
	}
	if _, err := dbc.Pool.Exec(ctx, `DROP TRIGGER person_merge_test_fail ON people`); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `DROP FUNCTION person_merge_test_fail()`); err != nil {
		t.Fatal(err)
	}
	result, err := store.MergePeople(ctx, sourceID.String(), keeperID.String(), false)
	if err != nil || result.DryRun || result.Deleted || !result.Archived {
		t.Fatalf("merge = %+v, %v", result, err)
	}
	var refs, spans, embeddings int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*),sum(jsonb_array_length(sample_spans)) FROM voice_profile_references r JOIN voice_profiles p ON p.id=r.profile_id WHERE p.person_id=$1`, keeperID).Scan(&refs, &spans); err != nil || refs != 2 || spans != 3 {
		t.Fatalf("merged voice references/spans = %d/%d, %v", refs, spans, err)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM voice_reference_embeddings e JOIN voice_profile_references r ON r.id=e.reference_id JOIN voice_profiles p ON p.id=r.profile_id WHERE p.person_id=$1`, keeperID).Scan(&embeddings); err != nil || embeddings != 2 {
		t.Fatalf("merged embedding count = %d, %v", embeddings, err)
	}
	var winnerVector string
	var winnerSamples int
	var winnerSeconds float64
	if err := dbc.Pool.QueryRow(ctx, `SELECT e.vector_json::text,e.sample_count,e.speech_seconds FROM voice_reference_embeddings e JOIN voice_profile_references r ON r.id=e.reference_id WHERE r.profile_id=$1 AND r.sample_start_seconds=0`, keeperProfile).Scan(&winnerVector, &winnerSamples, &winnerSeconds); err != nil || winnerVector != `[0.9, 0.8]` || winnerSamples != 2 || winnerSeconds != 3 {
		t.Fatalf("embedding winner tuple = %q/%d/%.1f, %v", winnerVector, winnerSamples, winnerSeconds, err)
	}
	var keeperEnabled bool
	var keeperEligibility string
	if err := dbc.Pool.QueryRow(ctx, `SELECT enabled,eligibility FROM voice_profiles WHERE person_id=$1 AND tenant_id=$2`, keeperID, tenant).Scan(&keeperEnabled, &keeperEligibility); err != nil || keeperEnabled || keeperEligibility != "consented" {
		t.Fatalf("keeper voice settings changed to enabled=%v eligibility=%q, %v", keeperEnabled, keeperEligibility, err)
	}
	var proposalPerson, runner pgtype.UUID
	var runnerName string
	var runnerScore *float64
	var margin float64
	if err := dbc.Pool.QueryRow(ctx, `SELECT person_id,runner_up_person_id,runner_up_name,runner_up_score,margin FROM speaker_match_proposals WHERE video_id=$1 AND speaker='speaker_0'`, video).Scan(&proposalPerson, &runner, &runnerName, &runnerScore, &margin); err != nil || uuid.UUID(proposalPerson.Bytes) != keeperID || runner.Valid || runnerName != "" || runnerScore != nil || margin != 0 {
		t.Fatalf("merged proposal self-runner cleanup = %s / %v / %q / %v / %.2f, %v", proposalPerson, runner, runnerName, runnerScore, margin, err)
	}
	var relinkedRunner pgtype.UUID
	var relinkedName string
	var relinkedScore *float64
	var relinkedMargin float64
	if err := dbc.Pool.QueryRow(ctx, `SELECT runner_up_person_id,runner_up_name,runner_up_score,margin FROM speaker_match_proposals WHERE video_id=$1 AND speaker='speaker_1'`, video).Scan(&relinkedRunner, &relinkedName, &relinkedScore, &relinkedMargin); err != nil || uuid.UUID(relinkedRunner.Bytes) != keeperID || relinkedName != "Keeper" || relinkedScore == nil || *relinkedScore != 0.6 || relinkedMargin != 0.1 {
		t.Fatalf("other candidate runner-up relink = %s/%q/%v/%.2f, %v", relinkedRunner, relinkedName, relinkedScore, relinkedMargin, err)
	}
	var keptRunner pgtype.UUID
	var keptRunnerName string
	var keptRunnerScore *float64
	if err := dbc.Pool.QueryRow(ctx, `SELECT runner_up_person_id,runner_up_name,runner_up_score FROM speaker_match_proposals WHERE video_id=$1 AND speaker='speaker_2'`, video).Scan(&keptRunner, &keptRunnerName, &keptRunnerScore); err != nil || uuid.UUID(keptRunner.Bytes) != keeperID || keptRunnerName != "Keeper" || keptRunnerScore == nil || *keptRunnerScore != 0.58 {
		t.Fatalf("unrelated target runner-up changed = %s/%q/%v, %v", keptRunner, keptRunnerName, keptRunnerScore, err)
	}
	got, err := store.Get(ctx, keeperID.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Aliases) != 3 {
		t.Fatalf("merged aliases = %#v", got.Aliases)
	}
	mergedAliases := map[string]bool{}
	for _, alias := range got.Aliases {
		mergedAliases[alias.Name] = alias.Offensive
	}
	_, formerAlias := mergedAliases["Former Alias"]
	_, formerName := mergedAliases["Former Name"]
	if !formerAlias || !formerName || !mergedAliases["shared alias"] {
		t.Fatalf("merged alias names/flags = %#v", got.Aliases)
	}
	if len(got.Shows) != 1 || got.Shows[0].ShowCreatorID != uuid.UUID(showID.Bytes).String() {
		t.Fatalf("merged shows = %#v", got.Shows)
	}
	var startsOn, endsOn string
	if err := dbc.Pool.QueryRow(ctx, `SELECT starts_on::text,ends_on::text FROM person_shows WHERE person_id=$1 AND show_creator_id=$2 AND role='host'`, keeperID, showID).Scan(&startsOn, &endsOn); err != nil || startsOn != "2019-01-01" || endsOn != "2022-01-01" {
		t.Fatalf("merged show date range = %s..%s, %v", startsOn, endsOn, err)
	}
	var status string
	var revision int32
	if err := dbc.Pool.QueryRow(ctx, `SELECT status,revision FROM wiki_pages WHERE slug='former-name'`).Scan(&status, &revision); err != nil || status != "archived" || revision != 2 {
		t.Fatalf("archived wiki page = %q/%d, %v", status, revision, err)
	}
	var history int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM wiki_revisions WHERE slug='former-name'`).Scan(&history); err != nil || history != 2 {
		t.Fatalf("wiki history count = %d, %v", history, err)
	}
	var winner pgtype.UUID
	if err := dbc.Pool.QueryRow(ctx, `SELECT merged_into FROM people WHERE id=$1`, sourceID).Scan(&winner); err != nil || uuid.UUID(winner.Bytes) != keeperID {
		t.Fatalf("merged_into = %v, %v", winner, err)
	}
	if _, err := store.MergePeople(ctx, sourceID.String(), keeperID.String(), false); err == nil {
		t.Fatal("already merged source accepted")
	}
}

func personMergeFingerprint(ctx context.Context, dbc *db.DatabaseConnection, from, into uuid.UUID) (string, error) {
	var value string
	err := dbc.Pool.QueryRow(ctx, `SELECT md5(
COALESCE((SELECT string_agg(person_id::text||':'||alias||':'||offensive::text,',' ORDER BY person_id,alias) FROM person_aliases),'')||'|'||
COALESCE((SELECT string_agg(person_id::text||':'||show_creator_id::text||':'||role||':'||COALESCE(starts_on::text,'')||':'||COALESCE(ends_on::text,''),',' ORDER BY person_id,show_creator_id,role) FROM person_shows),'')||'|'||
COALESCE((SELECT string_agg(p.person_id::text||':'||r.id::text||':'||r.sample_start_seconds::text||':'||COALESCE(r.sample_end_seconds::text,'')||':'||r.sample_spans::text,',' ORDER BY p.person_id,r.id) FROM voice_profile_references r JOIN voice_profiles p ON p.id=r.profile_id),'')||'|'||
COALESCE((SELECT string_agg(p.person_id::text||':'||e.reference_id::text||':'||e.model_fingerprint||':'||e.embedding_index::text||':'||e.vector_json::text||':'||e.sample_count::text||':'||e.speech_seconds::text||':'||e.updated_at::text,',' ORDER BY p.person_id,e.reference_id,e.model_fingerprint,e.embedding_index) FROM voice_reference_embeddings e JOIN voice_profile_references r ON r.id=e.reference_id JOIN voice_profiles p ON p.id=r.profile_id),'')||'|'||
COALESCE((SELECT string_agg(video_id::text||':'||person_id::text||':'||person_name||':'||score::text||':'||COALESCE(runner_up_person_id::text,'')||':'||runner_up_name||':'||COALESCE(runner_up_score::text,'')||':'||margin::text,',' ORDER BY video_id,speaker,person_id) FROM speaker_match_proposals),'')||'|'||
COALESCE((SELECT string_agg(slug||':'||status||':'||revision::text,',' ORDER BY slug) FROM wiki_pages WHERE person_id=ANY($1::uuid[])),'')||'|'||
COALESCE((SELECT string_agg(id::text||':'||COALESCE(merged_into::text,''),',' ORDER BY id) FROM people WHERE id=ANY($1::uuid[])),'')
)`, []uuid.UUID{from, into}).Scan(&value)
	return value, err
}
