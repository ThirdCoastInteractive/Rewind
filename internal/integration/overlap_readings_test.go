//go:build integration

package integration

import (
	"testing"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/internal/voicematch"
)

func TestThreeSpeakerReadingsAreScopedToActualTurns(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	actor, tenant := voiceMatchUUID(), voiceMatchUUID()
	if _, err := dbc.Pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", actor, actor.String()); err != nil {
		t.Fatal(err)
	}
	v := voiceMatchInsertVideo(t, ctx, dbc.Pool, actor, tenant, "three guests")
	voiceMatchInsertTurns(t, ctx, dbc.Pool, v, []byte(`[{"start":0,"end":4,"speaker":"speaker_0"},{"start":1,"end":4,"speaker":"speaker_1"},{"start":2,"end":4,"speaker":"speaker_2"}]`))
	s, err := speakeridentity.LoadForTranscript(ctx, q, v)
	if err != nil {
		t.Fatal(err)
	}
	in := voicematch.PublishInput{VideoID: v, SourceFingerprint: s.SourceFingerprint, TurnHash: s.TurnHash, ModelFingerprint: "fixture"}
	var rs []voicematch.Region
	for i, name := range []string{"stream_1", "stream_2", "stream_3"} {
		r := voicematch.Region{Start: 2, End: 4, Labels: []string{"speaker_0", "speaker_1", "speaker_2"}, Profile: name, Anonymous: true, Partial: true}
		if i < 2 {
			r.Words = []analysistimeline.SeparatedWord{{Text: []string{"yes", "wait"}[i], At: 2.1}}
		}
		rs = append(rs, r)
	}
	if err = voicematch.PublishRegions(ctx, q, in, s.Turns, nil, rs); err != nil {
		t.Fatal(err)
	}
	loaded, err := speakeridentity.LoadForTranscript(ctx, q, v)
	if err != nil || len(loaded.Turns) != 3 || len(loaded.Anonymous) != 2 || len(loaded.Identities) != 0 {
		t.Fatalf("anonymous evidence changed original identities: %+v, %v", loaded, err)
	}
	if _, err = dbc.Pool.Exec(ctx, "update speaker_turns set turn_hash='replaced' where video_id=$1", v); err != nil {
		t.Fatal(err)
	}
	loaded, err = speakeridentity.LoadForTranscript(ctx, q, v)
	if err != nil || len(loaded.Anonymous) != 0 {
		t.Fatalf("stale results survived: %+v %v", loaded, err)
	}
}
