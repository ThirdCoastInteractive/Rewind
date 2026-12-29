//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/voicematch"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

func TestVoiceEnrollmentRangesPersistExactPreviewAndAllowDistinctRanges(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{
		DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	plugin.Use(plugin.Set{ML: &builtin.LocalML{DB: dbc}})

	user, tenant, creator, person := voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID()
	username := "voice-range-" + uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')`, user, username); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,'range fixture')`, creator); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO people(id,name,creator_id) VALUES($1,'range fixture',$2)`, person, creator); err != nil {
		t.Fatal(err)
	}
	video := voiceMatchInsertVideo(t, ctx, pool, user, tenant, "range enrollment fixture")
	if _, err := pool.Exec(ctx, `UPDATE videos SET duration_seconds=110 WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	var turnRows []map[string]any
	for base := 0; base < 100; base += 10 {
		turnRows = append(turnRows, map[string]any{"start": float64(base), "end": float64(base + 9), "speaker": "speaker_0"})
	}
	turnJSON, err := json.Marshal(turnRows)
	if err != nil {
		t.Fatal(err)
	}
	voiceMatchInsertTurns(t, ctx, pool, video, turnJSON)
	voiceMatchInsertIdentity(t, ctx, pool, video, creator, person, user)

	input := voicematch.EnrollmentInput{
		VideoID: video, ExpectedPersonID: person, ExpectedTenantID: tenant,
		SourceFingerprint: "source-a", TurnHash: "turns-a", Speaker: "speaker_0",
		Eligibility: "consented", ActorID: user, RangeStartSeconds: 0, RangeEndSeconds: 45,
	}
	beforeRefs := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM voice_profile_references WHERE video_id=$1`, video)
	beforeJobs := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM ml_jobs WHERE video_id=$1 AND kind='voice_match'`, video)
	short := input
	short.RangeEndSeconds = 20
	shortPreview, err := voicematch.PrepareEnrollment(ctx, dbc, short)
	if err != nil || shortPreview.Status != voicematch.StatusPartial || shortPreview.SpeechSeconds >= voicematch.MinimumEnrollmentSpeechSeconds {
		t.Fatalf("short preview=%+v err=%v, want partial below speech threshold", shortPreview, err)
	}
	wrongTenant := input
	wrongTenant.ExpectedTenantID = voiceMatchUUID()
	if _, err := voicematch.PrepareEnrollment(ctx, dbc, wrongTenant); err != voicematch.ErrStale {
		t.Fatalf("wrong-tenant preview err=%v, want stale", err)
	}
	wrongVersion := input
	wrongVersion.TurnHash = "stale-turn-hash"
	if _, err := voicematch.PrepareEnrollment(ctx, dbc, wrongVersion); err != voicematch.ErrStale {
		t.Fatalf("stale preview err=%v, want stale", err)
	}
	preview, err := voicematch.PrepareEnrollment(ctx, dbc, input)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Status != voicematch.StatusWouldEnroll || preview.Samples < 3 || preview.SpeechSeconds < 30 {
		t.Fatalf("preview=%+v, want ready range with >=3 samples and >=30 seconds", preview)
	}
	if got := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM voice_profile_references WHERE video_id=$1`, video); got != beforeRefs {
		t.Fatalf("dry-run changed references: before=%d after=%d", beforeRefs, got)
	}
	if got := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM ml_jobs WHERE video_id=$1 AND kind='voice_match'`, video); got != beforeJobs {
		t.Fatalf("dry-run changed jobs: before=%d after=%d", beforeJobs, got)
	}

	input.SampleSpans = preview.SampleSpans
	if _, err := voicematch.Enroll(ctx, dbc, input); err != nil {
		t.Fatal(err)
	}
	var storedStart float64
	var storedEnd *float64
	var storedSpans []byte
	if err := pool.QueryRow(ctx, `SELECT sample_start_seconds,sample_end_seconds,sample_spans FROM voice_profile_references WHERE video_id=$1`, video).Scan(&storedStart, &storedEnd, &storedSpans); err != nil {
		t.Fatal(err)
	}
	if storedStart != input.RangeStartSeconds || storedEnd == nil || *storedEnd != input.RangeEndSeconds {
		t.Fatalf("stored range [%v,%v], want [%v,%v]", storedStart, storedEnd, input.RangeStartSeconds, input.RangeEndSeconds)
	}
	var gotSpans []voicematch.SpeakerReelSnippet
	if err := json.Unmarshal(storedSpans, &gotSpans); err != nil {
		t.Fatal(err)
	}
	if len(gotSpans) != len(preview.SampleSpans) {
		t.Fatalf("stored spans=%v, preview=%v", gotSpans, preview.SampleSpans)
	}
	for i := range gotSpans {
		if math.Abs(gotSpans[i].Start-preview.SampleSpans[i].Start) > .001 || math.Abs(gotSpans[i].End-preview.SampleSpans[i].End) > .001 {
			t.Fatalf("stored spans=%v, preview=%v", gotSpans, preview.SampleSpans)
		}
	}

	second := input
	second.RangeStartSeconds, second.RangeEndSeconds, second.SampleSpans = 50, 100, nil
	secondPreview, err := voicematch.PrepareEnrollment(ctx, dbc, second)
	if err != nil || secondPreview.Status != voicematch.StatusWouldEnroll {
		t.Fatalf("second preview=%+v err=%v", secondPreview, err)
	}
	second.SampleSpans = secondPreview.SampleSpans
	if _, err := voicematch.Enroll(ctx, dbc, second); err != nil {
		t.Fatal(err)
	}
	if got := voiceMatchCount(t, ctx, pool, `SELECT COUNT(*)::int FROM voice_profile_references WHERE video_id=$1`, video); got != 2 {
		t.Fatalf("range references=%d, want 2", got)
	}

	for _, bounds := range [][2]float64{{-1, 20}, {10, 10}, {0, 111}, {0, math.NaN()}, {0, math.Inf(1)}} {
		invalid := input
		invalid.RangeStartSeconds, invalid.RangeEndSeconds, invalid.SampleSpans = bounds[0], bounds[1], preview.SampleSpans
		if _, err := voicematch.PrepareEnrollment(ctx, dbc, invalid); err == nil {
			t.Fatalf("PrepareEnrollment accepted invalid range %s", fmt.Sprint(bounds))
		}
	}
}

// Keep pgx-specific types referenced here so fixture helpers remain strongly typed.
var _ = pgtype.UUID{}
var _ *pgxpool.Pool
