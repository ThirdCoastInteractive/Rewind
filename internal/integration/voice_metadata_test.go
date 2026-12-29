//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"testing"
	"thirdcoast.systems/rewind/internal/voicematch"
)

func TestVoiceMetadataAndFencedDecisionEvidence(t *testing.T) {
	ctx := context.Background()
	dbc, owner, _ := stitchRenderDedupeDB(t, ctx)
	tenant := voiceMatchUUID()
	show := voiceMatchUUID()
	personal := voiceMatchUUID()
	if _, err := dbc.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,'show'),($2,'personal')`, show, personal); err != nil {
		t.Fatal(err)
	}
	host, cohost, guest, subject, linked, wikiPerson := voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID()
	for _, id := range []pgtype.UUID{host, cohost, guest, subject, linked, wikiPerson} {
		if _, err := dbc.Exec(ctx, `INSERT INTO people(id,name) VALUES($1,$2)`, id, id.String()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, `UPDATE people SET creator_id=$2 WHERE id=$1`, linked, personal); err != nil {
		t.Fatal(err)
	}
	for role, id := range map[string]pgtype.UUID{"host": host, "co-host": cohost, "guest": guest, "subject": subject} {
		if _, err := dbc.Exec(ctx, `INSERT INTO person_shows(person_id,show_creator_id,role) VALUES($1,$2,$3)`, id, show, role); err != nil {
			t.Fatal(err)
		}
	}
	channel := voiceMatchInsertChannel(t, ctx, dbc.Pool, personal, "personal")
	video := voiceMatchInsertVideo(t, ctx, dbc.Pool, owner, tenant, "No title inference")
	if _, err := dbc.Exec(ctx, `UPDATE videos SET channel_row_id=$2 WHERE id=$1`, video, channel); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO video_shows(video_id,show_creator_id,source) VALUES($1,$2,'manual')`, video, show); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO wiki_pages(tenant_id,tree,slug,title,body,creator_id,person_id) VALUES($1,'creator',$2,'Explicit person','',$3,$4)`, tenant, uuid.NewString(), personal, wikiPerson); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx)
	hosts, err := q.ListCreatorHostPersonIDs(ctx, show)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 2 {
		t.Fatalf("subjects or guests counted as hosts: %v", hosts)
	}
	links, err := q.ListVideoVoiceLinkedPersonIDs(ctx, video)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 2 {
		t.Fatalf("explicit links missing or inferred: %v", links)
	}
	voiceMatchInsertTurns(t, ctx, dbc.Pool, video, []byte(`[{"start":0,"end":13,"speaker":"speaker_0"}]`))
	job, lease := voiceMatchUUID(), voiceMatchUUID()
	if _, err := dbc.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status,input_hash,lease_token) VALUES($1,$2,'voice_match','processing','source-a:turns-a',$3)`, job, video, lease); err != nil {
		t.Fatal(err)
	}
	query, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	input := voicematch.PublishInput{JobID: job, LeaseToken: lease, Checkpoint: json.RawMessage(`{"keep":"yes"}`), VideoID: video, SourceFingerprint: "source-a", TurnHash: "turns-a", ModelFingerprint: "test-model"}
	if err := voicematch.Process(ctx, query, input); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var checkpoint []byte
	if err := dbc.QueryRow(ctx, `SELECT checkpoint FROM ml_jobs WHERE id=$1`, job).Scan(&checkpoint); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Keep  string `json:"keep"`
		Voice struct {
			Accepted  int `json:"accepted_matches"`
			Decisions []struct {
				Reason string `json:"reason"`
			} `json:"decisions"`
		} `json:"voice_match"`
	}
	if err := json.Unmarshal(checkpoint, &got); err != nil {
		t.Fatal(err)
	}
	if got.Keep != "yes" || got.Voice.Accepted != 0 || len(got.Voice.Decisions) != 1 || got.Voice.Decisions[0].Reason != "no_usable_target_embedding" {
		t.Fatalf("checkpoint %s", checkpoint)
	}
	input.LeaseToken = voiceMatchUUID()
	query, tx, err = dbc.NewWithTX(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := voicematch.Process(ctx, query, input); err != voicematch.ErrStale {
		t.Fatalf("stale lease wrote evidence: %v", err)
	}
}
