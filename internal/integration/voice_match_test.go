//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/internal/videoshows"
	"thirdcoast.systems/rewind/internal/voicematch"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

func TestVoiceMatchSamplingRecoveryIsCappedAndRespectsEvidence(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	user, tenant, creator, person := voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO creators(id,name) VALUES($1,'fixture creator')", creator)
	exec("INSERT INTO people(id,name,creator_id) VALUES($1,'fixture person',$2)", person, creator)
	makeVideo := func(tenantID pgtype.UUID, title string) pgtype.UUID {
		video := voiceMatchInsertVideo(t, ctx, dbc.Pool, user, tenantID, title)
		exec("UPDATE videos SET media='file',video_path='/downloads/voice-match-fixture.mp4' WHERE id=$1", video)
		voiceMatchInsertTurns(t, ctx, dbc.Pool, video, []byte(`[{"start":0,"end":20,"speaker":"speaker_0"}]`))
		return video
	}
	seed := makeVideo(tenant, "consented seed")
	voiceMatchInsertIdentity(t, ctx, dbc.Pool, seed, creator, person, user)
	profile, err := q.UpsertVoiceProfile(ctx, &db.UpsertVoiceProfileParams{TenantID: tenant, PersonID: person, Eligibility: "consented", ActorID: user})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := q.UpsertVoiceProfileReference(ctx, &db.UpsertVoiceProfileReferenceParams{
		ProfileID: profile.ID, VideoID: seed, SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_0", ActorID: user,
	})
	if err != nil {
		t.Fatal(err)
	}
	vector := make([]float64, 256)
	vector[0] = 1
	raw, err := json.Marshal(vector)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.InsertVoiceReferenceEmbedding(ctx, &db.InsertVoiceReferenceEmbeddingParams{
		ReferenceID: ref, ModelFingerprint: "fixture", SampleCount: 4, SpeechSeconds: 20, VectorJson: raw,
	}); err != nil {
		t.Fatal(err)
	}
	noEmbedding := `{"voice_match":{"decisions":[{"reason":"no_usable_target_embedding"}]}}`
	legacy := func(video pgtype.UUID, status, input, checkpoint, lastError string) {
		t.Helper()
		exec(`INSERT INTO ml_jobs(video_id,kind,status,model_digest,prompt_version,input_hash,checkpoint,last_error)
			VALUES($1,'voice_match',$2,$3,'voice-match-v1',$4,$5::jsonb,$6)`, video, status, voicematch.Model, input, checkpoint, lastError)
	}
	const currentInput = "source-a:turns-a"
	large := makeVideo(tenant, "request used to exceed server bounds")
	legacy(large, "failed", currentInput, "{}", `diarize HTTP 422: {"detail":"turns must be a bounded list"}`)
	fragmented := makeVideo(tenant, "clean solo speech fragmented into short turns")
	legacy(fragmented, "succeeded", currentInput, noEmbedding, "")
	stopped := makeVideo(tenant, "cancelled")
	legacy(stopped, "cancelled", currentInput, noEmbedding, "")
	held := makeVideo(tenant, "held")
	legacy(held, "succeeded", currentInput, noEmbedding, "")
	exec(`UPDATE videos SET automation_hold='{"kinds":["voice_match"]}' WHERE id=$1`, held)
	stale := makeVideo(tenant, "changed speaker turns")
	legacy(stale, "succeeded", "source-a:old-turns", noEmbedding, "")
	stranger := makeVideo(voiceMatchUUID(), "another tenant")
	legacy(stranger, "succeeded", currentInput, noEmbedding, "")
	ambiguous := makeVideo(tenant, "existing ambiguous match")
	legacy(ambiguous, "succeeded", currentInput, `{"voice_match":{"decisions":[{"reason":"ambiguous"}]}}`, "")

	reconcile := func(want int64) {
		t.Helper()
		n, err := q.ReconcileVoiceSampling(ctx, &db.ReconcileVoiceSamplingParams{
			QueueLimit: 1, ModelDigest: voicematch.Model, PromptVersion: voicematch.PromptVersion, Priority: voicematch.Priority,
		})
		if err != nil || n != want {
			t.Fatalf("reconciled %d jobs, want %d, err=%v", n, want, err)
		}
	}
	reconcile(1)
	reconcile(0)
	if n := voiceMatchCount(t, ctx, dbc.Pool, `SELECT count(*)::int FROM ml_jobs WHERE video_id=$1 AND prompt_version=$2 AND status='queued'`, large, voicematch.PromptVersion); n != 1 {
		t.Fatalf("failed legacy request was not recovered first: %d", n)
	}
	exec("UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1 AND prompt_version=$2", large, voicematch.PromptVersion)
	reconcile(1)
	if n := voiceMatchCount(t, ctx, dbc.Pool, `SELECT count(*)::int FROM ml_jobs WHERE video_id=$1 AND prompt_version=$2 AND status='queued'`, fragmented, voicematch.PromptVersion); n != 1 {
		t.Fatalf("fragmented-speech video was not queued: %d", n)
	}
	exec("UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1 AND prompt_version=$2", fragmented, voicematch.PromptVersion)
	reconcile(0)
}

func TestVoiceMatchEnrollmentTenantAndStaleSeedRules(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	plugin.Use(plugin.Set{ML: &builtin.LocalML{DB: dbc}})

	user := voiceMatchUUID()
	tenant := voiceMatchUUID()
	userName := "voice-match-test-" + uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, userName); err != nil {
		t.Fatal(err)
	}
	pppCreator, warskiCreator, kinoCreator := voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID()
	if _, err := pool.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,'PPP'),($2,'Warski'),($3,'Kino')`, pppCreator, warskiCreator, kinoCreator); err != nil {
		t.Fatal(err)
	}
	pppPerson, warskiPerson := voiceMatchUUID(), voiceMatchUUID()
	if _, err := pool.Exec(ctx, `INSERT INTO people(id,name,creator_id) VALUES($1,'PPP',$2),($3,'Warski',$4)`, pppPerson, pppCreator, warskiPerson, warskiCreator); err != nil {
		t.Fatal(err)
	}
	pppChannel := voiceMatchInsertChannel(t, ctx, pool, pppCreator, "PPP")
	kinoChannel := voiceMatchInsertChannel(t, ctx, pool, kinoCreator, "Kino")
	if _, err := pool.Exec(ctx, `INSERT INTO person_shows(show_creator_id,person_id,role) VALUES($1,$2,'host'),($1,$3,'host')`, kinoCreator, pppPerson, warskiPerson); err != nil {
		t.Fatal(err)
	}

	pppVideo := voiceMatchInsertVideo(t, ctx, pool, user, tenant, "ppp channel")
	showVideo := voiceMatchInsertVideo(t, ctx, pool, user, tenant, "ppp on kino")
	kinoVideo := voiceMatchInsertVideo(t, ctx, pool, user, tenant, "kino channel")
	if _, err := pool.Exec(ctx, `UPDATE videos SET channel_row_id=$2 WHERE id=$1`, pppVideo, pppChannel); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE videos SET channel_row_id=$2 WHERE id=$1`, showVideo, pppChannel); err != nil {
		t.Fatal(err)
	}
	if err := videoshows.New(pool).ReplaceLegacy(ctx, showVideo, tenant, &kinoCreator, user.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE videos SET channel_row_id=$2 WHERE id=$1`, kinoVideo, kinoChannel); err != nil {
		t.Fatal(err)
	}
	turns := []byte(`[{"start":0,"end":13,"speaker":"speaker_0"}]`)
	voiceMatchInsertTurns(t, ctx, pool, pppVideo, turns)
	// person_id is the enrollment key. creator_id stays the personal creator so Enroll still sees a manual identity while it reads creator_id.
	voiceMatchInsertIdentity(t, ctx, pool, pppVideo, pppCreator, pppPerson, user)
	voiceMatchInsertIdentity(t, ctx, pool, kinoVideo, pppCreator, pppPerson, user)

	if n := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM people WHERE creator_id=$1`, kinoCreator); n != 0 {
		t.Fatalf("kino people.creator_id rows = %d, want 0", n)
	}
	var warskiLink pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT creator_id FROM people WHERE id=$1`, warskiPerson).Scan(&warskiLink); err != nil || warskiLink != warskiCreator {
		t.Fatalf("warski creator link=%v err=%v", warskiLink, err)
	}
	voiceMatchExpectPlacement(t, ctx, pool, showVideo, pppChannel, pppCreator, kinoCreator)
	if show := voiceMatchShowCreator(t, ctx, pool, pppVideo); show.Valid {
		t.Fatalf("ppp video show before enroll = %v, want null", show)
	}

	profile, err := voicematch.Enroll(ctx, dbc, voicematch.EnrollmentInput{
		VideoID: pppVideo, SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_0",
		Eligibility: "public_figure", ActorID: user,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !profile.ID.Valid {
		t.Fatal("enroll returned no profile id")
	}

	var storedID pgtype.UUID
	var eligibility string
	if err := pool.QueryRow(ctx, `SELECT id, eligibility FROM voice_profiles WHERE person_id=$1`, pppPerson).Scan(&storedID, &eligibility); err != nil {
		t.Fatal(err)
	}
	if voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM voice_profiles WHERE person_id=$1`, pppPerson) != 1 || storedID != profile.ID || eligibility != "public_figure" {
		t.Fatalf("ppp profile id=%v stored=%v eligibility=%s", profile.ID, storedID, eligibility)
	}
	if voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM voice_profiles WHERE tenant_id=$1`, tenant) != 1 {
		t.Fatal("enrollment inserted a second voice profile")
	}
	var shared pgtype.UUID
	if err := pool.QueryRow(ctx, `
		SELECT p.id FROM video_speaker_identities i
		JOIN voice_profiles p ON p.person_id = i.person_id AND p.tenant_id=$3
		WHERE i.video_id=$1 AND i.speaker='speaker_0' AND i.person_id=$2`, kinoVideo, pppPerson, tenant).Scan(&shared); err != nil {
		t.Fatalf("kino video does not share the PPP profile: %v", err)
	}
	if shared != profile.ID {
		t.Fatalf("kino video profile = %v, want %v", shared, profile.ID)
	}
	if n := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM voice_profiles WHERE creator_id=$1`, kinoCreator); n != 0 {
		t.Fatalf("kino owns %d voice profiles", n)
	}
	if n := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM voice_profiles WHERE tenant_id=$1 AND person_id IS NULL`, tenant); n != 0 {
		t.Fatalf("voice profiles with null person_id = %d, want 0", n)
	}
	if n := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM voice_profiles vp WHERE vp.tenant_id=$1 AND vp.person_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM people p WHERE p.id=vp.person_id)`, tenant); n != 0 {
		t.Fatalf("voice profiles pointing at a missing person = %d", n)
	}
	if n := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM person_shows WHERE show_creator_id=$1 AND role='host'`, kinoCreator); n != 2 {
		t.Fatalf("kino host rows = %d, want 2", n)
	}
	var personCreator, hostCreator pgtype.UUID
	if err := pool.QueryRow(ctx, `
		SELECT p.creator_id, h.show_creator_id
		FROM people p
		JOIN person_shows h ON h.person_id = p.id
		WHERE p.id=$1 AND h.show_creator_id=$2 AND h.role='host'`, pppPerson, kinoCreator).Scan(&personCreator, &hostCreator); err != nil {
		t.Fatal(err)
	}
	if personCreator != pppCreator || hostCreator != kinoCreator {
		t.Fatalf("ppp person creator=%v kino host=%v", personCreator, hostCreator)
	}
	if n := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM person_shows WHERE show_creator_id=$1 AND person_id=$2 AND role='host'`, kinoCreator, warskiPerson); n != 1 {
		t.Fatalf("warski host row = %d, want 1", n)
	}
	// No database constraint stops a person-creator from also being a host. That check lives in handlers, so this test does not expect the insert to fail.
	voiceMatchExpectPlacement(t, ctx, pool, showVideo, pppChannel, pppCreator, kinoCreator)
	if show := voiceMatchShowCreator(t, ctx, pool, pppVideo); show.Valid {
		t.Fatalf("ppp video show after enroll = %v, want null", show)
	}

	if err := videoshows.New(pool).ReplaceLegacy(ctx, pppVideo, tenant, &pppCreator, user.String()); err != nil {
		t.Fatal(err)
	}
	if show := voiceMatchShowCreator(t, ctx, pool, pppVideo); show != pppCreator {
		t.Fatalf("show set to publishing creator = %v, want %v", show, pppCreator)
	}
	if err := videoshows.New(pool).ReplaceLegacy(ctx, pppVideo, tenant, nil, user.String()); err != nil {
		t.Fatal(err)
	}
	if show := voiceMatchShowCreator(t, ctx, pool, pppVideo); show.Valid {
		t.Fatalf("ppp video show after reset = %v, want null", show)
	}
	var channel pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT channel_row_id FROM videos WHERE id=$1`, pppVideo).Scan(&channel); err != nil {
		t.Fatal(err)
	}
	if channel != pppChannel {
		t.Fatalf("ppp video channel = %v, want %v", channel, pppChannel)
	}
	voiceMatchExpectPlacement(t, ctx, pool, showVideo, pppChannel, pppCreator, kinoCreator)
}

func TestSpeakerMatchReviewRejectionIsVersionedAndTenantScoped(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	user, tenant, creator, person, unprofiledPerson := voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID()
	userName := "speaker-review-" + uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')`, user, userName); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,'review')`, creator); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO people(id,name,creator_id) VALUES($1,'review person',$2),($3,'unprofiled person',NULL)`, person, creator, unprofiledPerson); err != nil {
		t.Fatal(err)
	}
	video := voiceMatchInsertVideo(t, ctx, pool, user, tenant, "review candidate")
	voiceMatchInsertTurns(t, ctx, pool, video, []byte(`[{"start":1,"end":7,"speaker":"speaker_2"},{"start":10,"end":16,"speaker":"speaker_2"}]`))
	_, err := dbc.Queries(ctx).UpsertVoiceProfile(ctx, &db.UpsertVoiceProfileParams{TenantID: tenant, PersonID: person, Eligibility: "public_figure", ActorID: user})
	if err != nil {
		t.Fatal(err)
	}
	if err := dbc.Queries(ctx).UpsertSpeakerMatchProposal(ctx, &db.UpsertSpeakerMatchProposalParams{
		VideoID: video, SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_2", PersonID: person,
		PersonName: "review person", Score: .91, RunnerUpName: "", Margin: .91, SpeechSeconds: 12,
		Snippets: []byte(`[{"start":1,"end":7},{"start":10,"end":16}]`), ModelFingerprint: "model-a",
	}); err != nil {
		t.Fatal(err)
	}
	store := voicematch.NewDBStore(dbc)
	page, err := store.ListReviews(ctx, tenant.String(), person.String(), 10, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].VideoID != video.String() || len(page.Items[0].Snippets) != 2 {
		t.Fatalf("review page=%+v err=%v", page, err)
	}
	other, err := store.ListReviews(ctx, voiceMatchUUID().String(), person.String(), 10, 0)
	if err != nil || len(other.Items) != 0 {
		t.Fatalf("cross-tenant reviews=%+v err=%v", other, err)
	}
	decision := voicematch.ReviewDecision{TenantID: tenant.String(), VideoID: video.String(), SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_2", PersonID: person.String(), ActorID: user.String()}
	if err := store.RejectReview(ctx, decision); err != nil {
		t.Fatal(err)
	}
	page, err = store.ListReviews(ctx, tenant.String(), person.String(), 10, 0)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("rejected proposal remains visible: %+v err=%v", page, err)
	}
	if count, err := store.CountReviews(ctx, tenant.String(), person.String()); err != nil || count != 0 {
		t.Fatalf("review count=%d err=%v", count, err)
	}
	// The same exact diarization version is suppressed even if matching writes it again.
	if err := dbc.Queries(ctx).UpsertSpeakerMatchProposal(ctx, &db.UpsertSpeakerMatchProposalParams{
		VideoID: video, SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_2", PersonID: person,
		PersonName: "review person", Score: .92, RunnerUpName: "", Margin: .92, SpeechSeconds: 12,
		Snippets: []byte(`[]`), ModelFingerprint: "model-a",
	}); err != nil {
		t.Fatal(err)
	}
	page, err = store.ListReviews(ctx, tenant.String(), person.String(), 10, 0)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("same-version rejection was not durable: %+v err=%v", page, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE speaker_turns SET turn_hash='turns-b' WHERE video_id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if err := store.RejectReview(ctx, decision); !errors.Is(err, voicematch.ErrStale) {
		t.Fatalf("stale rejection err=%v", err)
	}
	decision.TurnHash = "turns-b"
	decision.PersonID = unprofiledPerson.String()
	decision.TenantID = voiceMatchUUID().String()
	if _, err := store.AssignReview(ctx, decision); !errors.Is(err, speakeridentity.ErrInvalidReference) {
		t.Fatalf("cross-tenant assignment err=%v", err)
	}
	decision.TenantID = tenant.String()
	state, err := store.AssignReview(ctx, decision)
	if err != nil || state.Identities["speaker_2"].PersonID != unprofiledPerson.String() {
		t.Fatalf("unprofiled-person assignment state=%+v err=%v", state, err)
	}
}

func TestVoiceMatchWorkerDoesNotPromoteRejectedCandidate(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	user, tenant, creatorA, creatorB := voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID()
	userName := "voice-rejection-worker-" + uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')`, user, userName); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,'first'),($2,'second')`, creatorA, creatorB); err != nil {
		t.Fatal(err)
	}
	personA, personB := voiceMatchUUID(), voiceMatchUUID()
	if _, err := pool.Exec(ctx, `INSERT INTO people(id,name,creator_id) VALUES($1,'first',$2),($3,'second',$4)`, personA, creatorA, personB, creatorB); err != nil {
		t.Fatal(err)
	}
	seedVideoA := voiceMatchInsertVideo(t, ctx, pool, user, tenant, "seed-a")
	seedVideoB := voiceMatchInsertVideo(t, ctx, pool, user, tenant, "seed-b")
	targetVideo := voiceMatchInsertVideo(t, ctx, pool, user, tenant, "target")
	voiceMatchInsertTurns(t, ctx, pool, seedVideoA, []byte(`[{"start":0,"end":13,"speaker":"speaker_0"}]`))
	voiceMatchInsertTurns(t, ctx, pool, seedVideoB, []byte(`[{"start":0,"end":13,"speaker":"speaker_0"}]`))
	voiceMatchInsertTurns(t, ctx, pool, targetVideo, []byte(`[{"start":0,"end":6,"speaker":"speaker_7"},{"start":8,"end":14,"speaker":"speaker_7"}]`))
	voiceMatchInsertIdentity(t, ctx, pool, seedVideoA, creatorA, personA, user)
	voiceMatchInsertIdentity(t, ctx, pool, seedVideoB, creatorB, personB, user)
	q := dbc.Queries(ctx)
	profileA, err := q.UpsertVoiceProfile(ctx, &db.UpsertVoiceProfileParams{TenantID: tenant, PersonID: personA, Eligibility: "public_figure", ActorID: user})
	if err != nil {
		t.Fatal(err)
	}
	profileB, err := q.UpsertVoiceProfile(ctx, &db.UpsertVoiceProfileParams{TenantID: tenant, PersonID: personB, Eligibility: "public_figure", ActorID: user})
	if err != nil {
		t.Fatal(err)
	}
	refA, err := q.UpsertVoiceProfileReference(ctx, &db.UpsertVoiceProfileReferenceParams{ProfileID: profileA.ID, VideoID: seedVideoA, SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_0", ActorID: user})
	if err != nil {
		t.Fatal(err)
	}
	refB, err := q.UpsertVoiceProfileReference(ctx, &db.UpsertVoiceProfileReferenceParams{ProfileID: profileB.ID, VideoID: seedVideoB, SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_0", ActorID: user})
	if err != nil {
		t.Fatal(err)
	}
	vecA, vecB := make([]float64, voicematch.VectorDimensions), make([]float64, voicematch.VectorDimensions)
	vecA[0] = 1
	vecB[0], vecB[1] = .98, .2
	for i, ref := range []pgtype.UUID{refA, refB} {
		vec := vecA
		if i == 1 {
			vec = vecB
		}
		raw, _ := json.Marshal(vec)
		if err := q.InsertVoiceReferenceEmbedding(ctx, &db.InsertVoiceReferenceEmbeddingParams{ReferenceID: ref, ModelFingerprint: "model-a", EmbeddingIndex: 0, VectorJson: raw, SampleCount: 3, SpeechSeconds: 13}); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertSpeakerMatchRejection(ctx, &db.InsertSpeakerMatchRejectionParams{VideoID: targetVideo, SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_7", PersonID: personA, ActorID: user}); err != nil {
		t.Fatal(err)
	}
	probe := make([]float64, voicematch.VectorDimensions)
	probe[0], probe[1] = 1, .05
	tx, err := dbc.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	input := voicematch.PublishInput{VideoID: targetVideo, SourceFingerprint: "source-a", TurnHash: "turns-a", ModelFingerprint: "model-a", Embeddings: []voicematch.Embedding{{Speaker: "speaker_7", Vector: probe, SampleCount: 3, SpeechSeconds: 12}}}
	if err := voicematch.Process(ctx, db.New(tx), input); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if n := voiceMatchCount(t, ctx, pool, `SELECT count(*)::int FROM voice_auto_matches WHERE video_id=$1 AND source_fingerprint='source-a' AND turn_hash='turns-a'`, targetVideo); n != 0 {
		t.Fatalf("rejected top candidate promoted a worker match, count=%d", n)
	}
	store := voicematch.NewDBStore(dbc)
	page, err := store.ListReviews(ctx, tenant.String(), personB.String(), 10, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].PersonID != personB.String() || page.Items[0].Margin != 0 {
		var proposalCount, rejectionCount int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM speaker_match_proposals WHERE video_id=$1`, targetVideo).Scan(&proposalCount)
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM speaker_match_rejections WHERE video_id=$1`, targetVideo).Scan(&rejectionCount)
		t.Fatalf("runner-up review page=%+v err=%v proposals=%d rejections=%d", page, err, proposalCount, rejectionCount)
	}
}

func voiceMatchCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func voiceMatchShowCreator(t *testing.T, ctx context.Context, pool *pgxpool.Pool, video pgtype.UUID) pgtype.UUID {
	t.Helper()
	var show pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT show_creator_id FROM videos WHERE id=$1`, video).Scan(&show); err != nil {
		t.Fatal(err)
	}
	return show
}

func voiceMatchExpectPlacement(t *testing.T, ctx context.Context, pool *pgxpool.Pool, video, wantChannel, wantChannelCreator, wantShow pgtype.UUID) {
	t.Helper()
	var channel, channelCreator, show pgtype.UUID
	if err := pool.QueryRow(ctx, `
		SELECT v.channel_row_id, c.creator_id, v.show_creator_id
		FROM videos v JOIN channels c ON c.id = v.channel_row_id
		WHERE v.id=$1`, video).Scan(&channel, &channelCreator, &show); err != nil {
		t.Fatal(err)
	}
	if channel != wantChannel || channelCreator != wantChannelCreator || show != wantShow {
		t.Fatalf("video placement channel=%v creator=%v show=%v", channel, channelCreator, show)
	}
}

func voiceMatchInsertIdentity(t *testing.T, ctx context.Context, pool *pgxpool.Pool, video, creator, person, actor pgtype.UUID) {
	t.Helper()
	if _, err := pool.Exec(ctx, `INSERT INTO video_speaker_identities(video_id,source_fingerprint,turn_hash,speaker,display_name,creator_id,person_id,actor_id)
		VALUES($1,'source-a','turns-a','speaker_0','PPP',$2,$3,$4)`, video, creator, person, actor); err != nil {
		t.Fatal(err)
	}
}

func voiceMatchInsertChannel(t *testing.T, ctx context.Context, pool *pgxpool.Pool, creator pgtype.UUID, name string) pgtype.UUID {
	t.Helper()
	channel := voiceMatchUUID()
	if _, err := pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,uploader,creator_id) VALUES($1,'youtube',$2,$3,$4)`, channel, channel.String(), name, creator); err != nil {
		t.Fatal(err)
	}
	return channel
}

func voiceMatchUUID() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }

func voiceMatchInsertVideo(t *testing.T, ctx context.Context, pool *pgxpool.Pool, actor, tenant pgtype.UUID, title string) pgtype.UUID {
	t.Helper()
	video := voiceMatchUUID()
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,tenant_id) VALUES($1,$2,$3,$4,$5)`, video, video.String(), actor, title, tenant); err != nil {
		t.Fatal(err)
	}
	return video
}

func voiceMatchInsertTurns(t *testing.T, ctx context.Context, pool *pgxpool.Pool, video pgtype.UUID, turns []byte) {
	t.Helper()
	if !json.Valid(turns) {
		t.Fatal("invalid turn fixture")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO speaker_turns(video_id,model,fingerprint,turns,source,source_fingerprint,turn_hash)
		VALUES($1,'fixture','fixture',$2,'diarized','source-a','turns-a')`, video, turns); err != nil {
		t.Fatal(err)
	}
}
