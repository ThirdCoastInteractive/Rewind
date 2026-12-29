//go:build integration

package integration

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"testing"
	"thirdcoast.systems/rewind/internal/audioevents"
)

// seedContextClaimPrerequisites isolates claim policy tests from missing analysis inputs.
func seedContextClaimPrerequisites(t *testing.T, ctx context.Context, tx pgx.Tx, video pgtype.UUID) {
	t.Helper()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE videos SET duration_seconds=30 WHERE id=$1", video)
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues,coverage)
 VALUES($1,'en','vtt','fixture conversation',to_tsvector('fixture conversation'),'','[{"start":0,"end":30,"text":"fixture conversation"}]','[[0,30]]')`, video)
	exec(`INSERT INTO audio_event_sets(video_id,source_fingerprint,model_digest,config_hash,status,coverage,config_version)
 VALUES($1,'fixture-source','yamnet-fixture',$2,'succeeded','{"start_ts":0,"end_ts":30}',$3)`, video, audioevents.ConfigHash(), audioevents.ConfigVersion)
	exec(`INSERT INTO speaker_turns(video_id,model,fingerprint,turns,source,source_fingerprint,turn_hash)
 VALUES($1,'nemotron-3','fixture-model','[{"start":0,"end":30,"speaker":"speaker_0"}]','audio','fixture-source','fixture-turns')`, video)
}
