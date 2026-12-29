//go:build integration

package integration

import (
	"testing"

	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestVoiceAutoEnrollmentOnConfirmedPersonSave(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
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
	video := voiceMatchInsertVideo(t, ctx, dbc.Pool, user, tenant, "auto enrollment")
	voiceMatchInsertTurns(t, ctx, dbc.Pool, video, []byte(`[{"start":0,"end":40,"speaker":"speaker_0"}]`))
	in := speakeridentity.SaveInput{VideoID: video, SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_0", PersonID: person, ActorID: user}
	save := func() {
		t.Helper()
		if _, err := speakeridentity.Save(ctx, dbc, in); err != nil {
			t.Fatal(err)
		}
	}
	counts := func(wantRefs, wantJobs int) {
		t.Helper()
		var refs, jobs int
		if err := dbc.Pool.QueryRow(ctx, "SELECT count(*) FROM voice_profile_references WHERE video_id=$1", video).Scan(&refs); err != nil {
			t.Fatal(err)
		}
		if err := dbc.Pool.QueryRow(ctx, "SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND kind='voice_match'", video).Scan(&jobs); err != nil {
			t.Fatal(err)
		}
		if refs != wantRefs || jobs != wantJobs {
			t.Fatalf("refs/jobs=%d/%d want %d/%d", refs, jobs, wantRefs, wantJobs)
		}
	}
	save()
	counts(0, 0) // A label alone does not invent eligibility.
	// Existing processing work must not swallow the new reference extraction.
	exec("INSERT INTO ml_jobs(video_id,kind,status,model_digest,prompt_version,input_hash) VALUES($1,'voice_match','processing','resemblyzer','voice-match-v2','source-a:turns-a')", video)
	in.VoiceEligibility = "consented"
	save()
	counts(1, 2)
	in.VoiceEligibility = ""
	in.DisplayName = "Edited display name"
	save()
	counts(1, 2) // Repeat/cosmetic saves create no work.
	other := voiceMatchInsertVideo(t, ctx, dbc.Pool, user, tenant, "later confirmed appearance")
	voiceMatchInsertTurns(t, ctx, dbc.Pool, other, []byte(`[{"start":0,"end":40,"speaker":"speaker_0"}]`))
	later := in
	later.VideoID = other
	later.VoiceEligibility = "skip"
	if _, err := speakeridentity.Save(ctx, dbc, later); err != nil {
		t.Fatal(err)
	}
	var learned int
	if err := dbc.Pool.QueryRow(ctx, "SELECT count(*) FROM voice_profile_references WHERE video_id=$1", other).Scan(&learned); err != nil {
		t.Fatal(err)
	}
	if learned != 0 {
		t.Fatal("explicit opt-out enrolled an existing eligible person")
	}
	later.VoiceEligibility = ""
	if _, err := speakeridentity.Save(ctx, dbc, later); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, "SELECT count(*) FROM voice_profile_references WHERE video_id=$1", other).Scan(&learned); err != nil {
		t.Fatal(err)
	}
	if learned != 1 {
		t.Fatal("later confirmed label did not automatically enroll")
	}
	exec("UPDATE voice_profiles SET enabled=false WHERE person_id=$1", person)
	exec("DELETE FROM voice_profile_references WHERE video_id=$1", video)
	save()
	counts(0, 2) // Disabled stays disabled.
	// A stale save must not create either identity or enrollment work.
	in.TurnHash = "stale"
	if _, err := speakeridentity.Save(ctx, dbc, in); err == nil {
		t.Fatal("stale save succeeded")
	}
	counts(0, 2)
}
