package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const dryRunVideoID = "11111111-1111-1111-1111-111111111111"

func TestDryRunDescribedOnWriteTools(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	for _, name := range []string{
		"tag_person", "enqueue_speaker_turns", "enqueue_sound_events",
		"enqueue_context_windows", "enqueue_speakers", "enqueue_audio_events", "enqueue_missing",
		"enqueue_transcribe", "set_caption_import", "enqueue_comment_classify", "enqueue_speech_tone",
		"release_parked_ml_jobs",
		"batch_export", "stitch_export_batch",
		"redo_transcript", "redo_context", "redo_audio",
		"skip_section", "remove_skip_section",
	} {
		desc, ok := names[name]
		if !ok || !strings.Contains(desc, "dry_run") || !strings.Contains(desc, "mcp:write") {
			t.Fatalf("%s description %q", name, desc)
		}
	}
}

func TestDryRunStillRequiresWrite(t *testing.T) {
	id := dryRunVideoID
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	checks := []struct {
		name string
		call func(context.Context) error
	}{
		{"release_parked_ml_jobs", func(ctx context.Context) error {
			_, _, err := releaseParkedMLJobs(nil)(ctx, nil, &releaseParkedArgs{DryRun: true})
			return err
		}},
		{"enqueue_context_windows", func(ctx context.Context) error {
			_, _, err := enqueueContextWindows(nil)(ctx, nil, &enqueueVideoArgs{VideoID: id, DryRun: true})
			return err
		}},
		{"enqueue_speakers", func(ctx context.Context) error {
			_, _, err := enqueueSpeakers(nil)(ctx, nil, &enqueueVideoArgs{VideoID: id, DryRun: true})
			return err
		}},
		{"enqueue_audio_events", func(ctx context.Context) error {
			_, _, err := enqueueAudioEvents(nil)(ctx, nil, &enqueueVideoArgs{VideoID: id, DryRun: true})
			return err
		}},
		{"enqueue_missing", func(ctx context.Context) error {
			_, _, err := enqueueMissing(nil)(ctx, nil, &enqueueVideoArgs{VideoID: id, DryRun: true})
			return err
		}},
		{"enqueue_transcribe", func(ctx context.Context) error {
			_, _, err := enqueueTranscribe(nil)(ctx, nil, &transcribeArgs{VideoID: id, DryRun: true})
			return err
		}},
		{"enqueue_speaker_turns", func(ctx context.Context) error {
			_, _, err := enqueueSpeakerTurns(nil)(ctx, nil, &enqueueMediaArgs{VideoID: id, DryRun: true})
			return err
		}},
		{"enqueue_sound_events", func(ctx context.Context) error {
			_, _, err := enqueueSoundEvents(nil)(ctx, nil, &enqueueMediaArgs{VideoID: id, DryRun: true})
			return err
		}},
		{"tag_person", func(ctx context.Context) error {
			_, _, err := tagPerson(nil)(ctx, nil, &tagPersonArgs{VideoID: id, SpeakerID: "speaker_0", Name: "Ada", DryRun: true})
			return err
		}},
		{"enqueue_comment_classify", func(ctx context.Context) error {
			_, _, err := enqueueCommentClassifyMCP(nil)(ctx, nil, &enqueueOSINTArgs{VideoID: id, DryRun: true})
			return err
		}},
		{"enqueue_speech_tone", func(ctx context.Context) error {
			_, _, err := enqueueSpeechToneMCP(nil)(ctx, nil, &enqueueOSINTArgs{VideoID: id, DryRun: true})
			return err
		}},
		{"skip_section", func(ctx context.Context) error {
			_, _, err := skipSection(nil)(ctx, nil, &skipSectionArgs{VideoID: id, Start: "0:00", End: "32:15", DryRun: true})
			return err
		}},
		{"remove_skip_section", func(ctx context.Context) error {
			_, _, err := removeSkipSection(nil)(ctx, nil, &removeSkipSectionArgs{VideoID: id, ZoneID: id, DryRun: true})
			return err
		}},
	}
	for _, tc := range checks {
		if err := tc.call(context.Background()); err == nil || !strings.Contains(err.Error(), "mcp:write") {
			t.Fatalf("%s anon: %v", tc.name, err)
		}
		if err := tc.call(read); err == nil || !strings.Contains(err.Error(), "mcp:write") {
			t.Fatalf("%s read: %v", tc.name, err)
		}
	}
}

func TestDryRunReleaseParkedDoesNotWrite(t *testing.T) {
	ctx := dryRunWriteCtx()
	res, _, err := releaseParkedMLJobs(nil)(ctx, nil, &releaseParkedArgs{Kind: "all", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	got := assertWould(t, res, wouldRelease)
	if got["kind"] != "" || got["priority"] != float64(plugin.PriorityReleased) {
		t.Fatalf("%v", got)
	}
	if _, _, err = releaseParkedMLJobs(nil)(ctx, nil, &releaseParkedArgs{Kind: "Nope", DryRun: true}); err == nil || !strings.Contains(err.Error(), "unknown kind") {
		t.Fatal(err)
	}
	if _, _, err = releaseParkedMLJobs(nil)(ctx, nil, &releaseParkedArgs{Kind: "audio_events"}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatal(err)
	}
}

func TestDryRunEnqueueContextDoesNotWrite(t *testing.T) {
	ctx := dryRunWriteCtx()
	if _, _, err := enqueueContextWindows(nil)(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatal(err)
	}
	writes := 0
	missing := errors.New("generate captions first: this video has no transcript")
	fn := runEnqueueContext(nil, func(context.Context, *db.DatabaseConnection, pgtype.UUID) error {
		return missing
	}, func(context.Context, *db.DatabaseConnection, pgtype.UUID) error {
		writes++
		return nil
	})
	if _, _, err := fn(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "no transcript") || writes != 0 {
		t.Fatalf("missing transcript err=%v writes=%d", err, writes)
	}
	fn = runEnqueueContext(nil, func(context.Context, *db.DatabaseConnection, pgtype.UUID) error {
		return nil
	}, func(context.Context, *db.DatabaseConnection, pgtype.UUID) error {
		writes++
		return errors.New("wrote")
	})
	res, _, err := fn(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true})
	if err != nil || writes != 0 {
		t.Fatalf("dry_run err=%v writes=%d", err, writes)
	}
	got := assertWould(t, res, wouldEnqueue)
	if got["kind"] != plugin.KindContext || got["video_id"] != dryRunVideoID {
		t.Fatalf("%v", got)
	}
	if _, _, err = fn(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID}); err == nil || writes != 1 {
		t.Fatalf("write path err=%v writes=%d", err, writes)
	}
}

func TestDryRunEnqueueArchivedMediaDoesNotWrite(t *testing.T) {
	mockReadyAudioEvents(t)
	ctx := dryRunMediaCtx(true)
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	id, err := parseUUID(dryRunVideoID)
	if err != nil {
		t.Fatal(err)
	}
	path := "https://example.test/video.mp4"
	loadOK := func(context.Context, *db.DatabaseConnection, string) (pgtype.UUID, string, error) {
		return id, path, nil
	}
	loadMissing := func(context.Context, *db.DatabaseConnection, string) (pgtype.UUID, string, error) {
		return pgtype.UUID{}, "", pgx.ErrNoRows
	}
	writes := 0
	speakers := runEnqueueSpeakers(nil, loadOK, func(context.Context, *db.Queries, pgtype.UUID, string) error {
		writes++
		return nil
	})
	if _, _, err = speakers(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "ml plugin not registered") || writes != 0 {
		t.Fatalf("plugin err=%v writes=%d", err, writes)
	}
	plugin.Use(plugin.Set{ML: &dryRunML{}})
	res, _, err := speakers(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true})
	if err != nil || writes != 0 {
		t.Fatalf("speakers dry_run err=%v writes=%d", err, writes)
	}
	if got := assertWould(t, res, wouldEnqueue); got["kind"] != plugin.KindDiarize || got["video_id"] != dryRunVideoID {
		t.Fatalf("%v", got)
	}
	missingSpeakers := runEnqueueSpeakers(nil, loadMissing, func(context.Context, *db.Queries, pgtype.UUID, string) error {
		writes++
		return nil
	})
	if _, _, err = missingSpeakers(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || writes != 0 {
		t.Fatalf("missing video err=%v writes=%d", err, writes)
	}
	off := dryRunMediaCtx(false)
	if _, _, err = speakers(off, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "turned off") || writes != 0 {
		t.Fatalf("disabled err=%v writes=%d", err, writes)
	}

	audioWrites := 0
	audio := runEnqueueAudioEvents(nil, loadOK, func(context.Context, *db.Queries, pgtype.UUID, string) error {
		audioWrites++
		return nil
	})
	res, _, err = audio(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true})
	if err != nil || audioWrites != 0 {
		t.Fatalf("audio dry_run err=%v writes=%d", err, audioWrites)
	}
	if got := assertWould(t, res, wouldEnqueue); got["kind"] != plugin.KindAudioEvents {
		t.Fatalf("%v", got)
	}
	if _, _, err = runEnqueueAudioEvents(nil, loadMissing, func(context.Context, *db.Queries, pgtype.UUID, string) error {
		audioWrites++
		return nil
	})(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || audioWrites != 0 {
		t.Fatalf("audio missing err=%v writes=%d", err, audioWrites)
	}

	missWrites := 0
	res, _, err = runEnqueueMissing(nil, loadOK, func(context.Context, pgtype.UUID, string) { missWrites++ })(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true})
	if err != nil || missWrites != 0 {
		t.Fatalf("missing-workflows dry_run err=%v writes=%d", err, missWrites)
	}
	got := assertWould(t, res, wouldEnqueue)
	if got["visual_index"] != "off" || got["video_id"] != dryRunVideoID {
		t.Fatalf("%v", got)
	}
	if _, _, err = runEnqueueMissing(nil, loadMissing, func(context.Context, pgtype.UUID, string) { missWrites++ })(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || missWrites != 0 {
		t.Fatalf("enqueue_missing video err=%v writes=%d", err, missWrites)
	}
	res, _, err = runEnqueueMissing(nil, loadOK, func(context.Context, pgtype.UUID, string) { missWrites++ })(ctx, nil, &enqueueVideoArgs{VideoID: dryRunVideoID})
	if err != nil || missWrites != 1 {
		t.Fatalf("enqueue_missing write err=%v writes=%d", err, missWrites)
	}
	if toolObject(t, res)["status"] != "queued" {
		t.Fatalf("%v", toolObject(t, res))
	}
}

func TestDryRunEnqueueTranscribeDoesNotWrite(t *testing.T) {
	ctx := dryRunWriteCtx()
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	id, err := parseUUID(dryRunVideoID)
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	loadMissing := func(context.Context, pgtype.UUID) (*db.Video, error) { return nil, pgx.ErrNoRows }
	fn := runEnqueueTranscribe(nil, loadMissing, func(context.Context, plugin.Job) (string, error) {
		writes++
		return "job", nil
	})
	if _, _, err = fn(ctx, nil, &transcribeArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "video not found") || writes != 0 {
		t.Fatalf("missing err=%v writes=%d", err, writes)
	}
	start := jsnum.F(1)
	if _, _, err = runEnqueueTranscribe(nil, func(context.Context, pgtype.UUID) (*db.Video, error) {
		t.Fatal("range check loaded a video")
		return nil, nil
	}, nil)(ctx, nil, &transcribeArgs{VideoID: dryRunVideoID, Start: &start, DryRun: true}); err == nil || !strings.Contains(err.Error(), "both start and end") {
		t.Fatal(err)
	}
	dur := int32(10)
	meta := &db.Video{ID: id, Media: "metadata", DurationSeconds: &dur}
	if _, _, err = runEnqueueTranscribe(nil, func(context.Context, pgtype.UUID) (*db.Video, error) {
		return meta, nil
	}, func(context.Context, plugin.Job) (string, error) {
		writes++
		return "job", nil
	})(ctx, nil, &transcribeArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "not archived") || writes != 0 {
		t.Fatalf("metadata err=%v writes=%d", err, writes)
	}
	end := jsnum.F(30)
	archived := &db.Video{ID: id, Media: "video", DurationSeconds: &dur}
	if _, _, err = runEnqueueTranscribe(nil, func(context.Context, pgtype.UUID) (*db.Video, error) {
		return archived, nil
	}, func(context.Context, plugin.Job) (string, error) {
		writes++
		return "job", nil
	})(ctx, nil, &transcribeArgs{VideoID: dryRunVideoID, Start: &start, End: &end, DryRun: true}); err == nil || !strings.Contains(err.Error(), "exceeds") || writes != 0 {
		t.Fatalf("range err=%v writes=%d", err, writes)
	}
	ready := runEnqueueTranscribe(nil, func(context.Context, pgtype.UUID) (*db.Video, error) {
		return archived, nil
	}, func(context.Context, plugin.Job) (string, error) {
		writes++
		return "job", nil
	})
	if _, _, err = ready(ctx, nil, &transcribeArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "ml plugin not registered") || writes != 0 {
		t.Fatalf("plugin err=%v writes=%d", err, writes)
	}
	plugin.Use(plugin.Set{ML: &dryRunML{}})
	res, _, err := ready(ctx, nil, &transcribeArgs{VideoID: dryRunVideoID, DryRun: true})
	if err != nil || writes != 0 {
		t.Fatalf("dry_run err=%v writes=%d", err, writes)
	}
	if got := assertWould(t, res, wouldEnqueue); got["kind"] != plugin.KindTranscribe || got["video_id"] != dryRunVideoID {
		t.Fatalf("%v", got)
	}
	res, _, err = ready(ctx, nil, &transcribeArgs{VideoID: dryRunVideoID})
	if err != nil || writes != 1 || toolObject(t, res)["status"] != "queued" {
		t.Fatalf("write err=%v writes=%d", err, writes)
	}
}

func TestDryRunEnqueueOSINTDoesNotWrite(t *testing.T) {
	ctx := dryRunWriteCtx()
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	id, err := parseUUID(dryRunVideoID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = enqueueCommentClassifyMCP(nil)(ctx, nil, &enqueueOSINTArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatal(err)
	}
	writes := 0
	missing := runEnqueueOSINTJob(nil, "comment_classify", true, func(context.Context, pgtype.UUID) (*db.Video, error) {
		return nil, pgx.ErrNoRows
	}, func(context.Context, pgtype.UUID, string, string) error {
		writes++
		return nil
	})
	if _, _, err = missing(ctx, nil, &enqueueOSINTArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "video not found") || writes != 0 {
		t.Fatalf("missing err=%v writes=%d", err, writes)
	}
	video := &db.Video{ID: id, Media: "video"}
	fn := runEnqueueOSINTJob(nil, "speech_tone", false, func(context.Context, pgtype.UUID) (*db.Video, error) {
		return video, nil
	}, func(context.Context, pgtype.UUID, string, string) error {
		writes++
		return nil
	})
	if _, _, err = fn(ctx, nil, &enqueueOSINTArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "ml plugin not registered") || writes != 0 {
		t.Fatalf("plugin err=%v writes=%d", err, writes)
	}
	plugin.Use(plugin.Set{ML: &dryRunML{}})
	res, _, err := fn(ctx, nil, &enqueueOSINTArgs{VideoID: dryRunVideoID, DryRun: true})
	if err != nil || writes != 0 {
		t.Fatalf("dry_run err=%v writes=%d", err, writes)
	}
	if got := assertWould(t, res, wouldEnqueue); got["kind"] != "speech_tone" || got["video_id"] != dryRunVideoID {
		t.Fatalf("%v", got)
	}
	res, _, err = fn(ctx, nil, &enqueueOSINTArgs{VideoID: dryRunVideoID})
	if err != nil || writes != 1 || toolObject(t, res)["status"] != "queued" {
		t.Fatalf("write err=%v writes=%d", err, writes)
	}
}

func TestDryRunSpeakerEnqueueAndTagDoNotWrite(t *testing.T) {
	mockReadyAudioEvents(t)
	ctx := dryRunMediaCtx(true)
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dbc := &db.DatabaseConnection{Pool: new(pgxpool.Pool)}
	id, err := parseUUID(dryRunVideoID)
	if err != nil {
		t.Fatal(err)
	}
	path := "https://example.test/speakers.mp4"
	video := &db.Video{ID: id, Media: "video", VideoPath: &path}
	fp, err := audioevents.FingerprintFile(path)
	if err != nil {
		t.Fatal(err)
	}
	current := &db.GetSpeakerTurnsRow{Fingerprint: "model", SourceFingerprint: fp, Turns: []byte(`[{"start":0,"end":1.5,"speaker":"speaker_0"}]`)}
	writes := 0
	enqueue := func(context.Context, *db.Queries, pgtype.UUID, string) error {
		writes++
		return nil
	}
	turns := func(context.Context, *db.Queries, pgtype.UUID) (*db.GetSpeakerTurnsRow, error) {
		return current, nil
	}
	loadVideo := func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error) { return video, nil }
	res, _, err := runEnqueueSpeakerTurns(dbc, loadVideo, turns, enqueue)(ctx, nil, &enqueueMediaArgs{VideoID: dryRunVideoID, DryRun: true})
	if err != nil || writes != 0 {
		t.Fatalf("already dry_run err=%v writes=%d", err, writes)
	}
	got := assertWould(t, res, wouldEnqueue)
	if got["already_present"] != true || got["kind"] != "diarize" {
		t.Fatalf("%v", got)
	}
	stale := &db.GetSpeakerTurnsRow{Fingerprint: "model", SourceFingerprint: "other", Turns: current.Turns}
	fresh := runEnqueueSpeakerTurns(dbc, loadVideo, func(context.Context, *db.Queries, pgtype.UUID) (*db.GetSpeakerTurnsRow, error) {
		return stale, nil
	}, enqueue)
	if _, _, err = fresh(ctx, nil, &enqueueMediaArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "ml plugin not registered") || writes != 0 {
		t.Fatalf("plugin err=%v writes=%d", err, writes)
	}
	plugin.Use(plugin.Set{ML: &dryRunML{}})
	res, _, err = fresh(ctx, nil, &enqueueMediaArgs{VideoID: dryRunVideoID, DryRun: true})
	if err != nil || writes != 0 {
		t.Fatalf("enqueue dry_run err=%v writes=%d", err, writes)
	}
	if got = assertWould(t, res, wouldEnqueue); got["already_present"] != false {
		t.Fatalf("%v", got)
	}
	if _, _, err = runEnqueueSpeakerTurns(dbc, func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error) {
		return nil, pgx.ErrNoRows
	}, turns, enqueue)(ctx, nil, &enqueueMediaArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "video not found") || writes != 0 {
		t.Fatalf("missing video err=%v writes=%d", err, writes)
	}
	res, _, err = fresh(ctx, nil, &enqueueMediaArgs{VideoID: dryRunVideoID})
	if err != nil || writes != 1 {
		t.Fatalf("write err=%v writes=%d", err, writes)
	}

	soundWrites := 0
	sound := runEnqueueSoundEvents(dbc, loadVideo, func(context.Context, *db.Queries, pgtype.UUID, string, string) (bool, error) {
		return false, nil
	}, func(context.Context, *db.Queries, pgtype.UUID, string, string) error {
		soundWrites++
		return nil
	})
	res, _, err = sound(ctx, nil, &enqueueMediaArgs{VideoID: dryRunVideoID, DryRun: true})
	if err != nil || soundWrites != 0 {
		t.Fatalf("sound dry_run err=%v writes=%d", err, soundWrites)
	}
	if got = assertWould(t, res, wouldEnqueue); got["kind"] != "audio_events" || got["already_present"] != false {
		t.Fatalf("%v", got)
	}
	if _, _, err = runEnqueueSoundEvents(dbc, func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error) {
		return nil, pgx.ErrNoRows
	}, func(context.Context, *db.Queries, pgtype.UUID, string, string) (bool, error) {
		t.Fatal("present checked a missing video")
		return false, nil
	}, func(context.Context, *db.Queries, pgtype.UUID, string, string) error {
		soundWrites++
		return nil
	})(ctx, nil, &enqueueMediaArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "video not found") || soundWrites != 0 {
		t.Fatalf("sound missing err=%v writes=%d", err, soundWrites)
	}

	saves := 0
	state := speakeridentity.State{
		SourceFingerprint: "fp",
		TurnHash:          "hash",
		Turns:             []analysistimeline.Turn{{Start: 0, End: 2, Speaker: "speaker_0"}},
	}
	load := func(context.Context, *db.Queries, pgtype.UUID) (speakeridentity.State, error) { return state, nil }
	save := func(context.Context, speakeridentity.SaveInput) (speakeridentity.State, error) {
		saves++
		return speakeridentity.State{Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: "Ada"},
		}}, nil
	}
	tag := runTagPerson(dbc, load, func(context.Context, pgtype.UUID) (string, error) {
		t.Fatal("name-only tag looked up a person")
		return "", nil
	}, save, func(context.Context, string) ([]tagPersonHit, error) {
		return nil, nil
	})
	actor := dryRunWriteCtx()
	res, _, err = tag(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "speaker_0", Name: "Ada", DryRun: true})
	if err != nil || saves != 0 {
		t.Fatalf("tag dry_run err=%v saves=%d", err, saves)
	}
	got = assertWould(t, res, wouldTag)
	if got["speaker_id"] != "speaker_0" || got["person"] != "Ada" || got["video_id"] != dryRunVideoID {
		t.Fatalf("%v", got)
	}
	if _, _, err = tag(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "missing", Name: "Ada", DryRun: true}); err == nil || !errors.Is(err, speakeridentity.ErrInvalidSpeaker) || saves != 0 {
		t.Fatalf("bad speaker err=%v saves=%d", err, saves)
	}
	if _, _, err = runTagPerson(dbc, func(context.Context, *db.Queries, pgtype.UUID) (speakeridentity.State, error) {
		return speakeridentity.State{}, nil
	}, nil, save, nil)(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "speaker_0", Name: "Ada", DryRun: true}); err == nil || !strings.Contains(err.Error(), "no speaker turns") || saves != 0 {
		t.Fatalf("no turns err=%v saves=%d", err, saves)
	}
	personID := "33333333-3333-3333-3333-333333333333"
	if _, _, err = runTagPerson(dbc, load, func(context.Context, pgtype.UUID) (string, error) {
		return "", speakeridentity.ErrInvalidReference
	}, save, func(context.Context, string) ([]tagPersonHit, error) {
		t.Fatal("person_id tag matched by name")
		return nil, nil
	})(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "speaker_0", PersonID: personID, DryRun: true}); err == nil || !errors.Is(err, speakeridentity.ErrInvalidReference) || saves != 0 {
		t.Fatalf("missing person err=%v saves=%d", err, saves)
	}
	res, _, err = tag(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "speaker_0", Name: "Ada"})
	if err != nil || saves != 1 || toolObject(t, res)["dry_run"] == true {
		t.Fatalf("tag write err=%v saves=%d", err, saves)
	}
}

func dryRunWriteCtx() context.Context {
	return withToken(context.Background(), &db.APIToken{
		UserID: pgtype.UUID{Bytes: [16]byte{2}, Valid: true},
		Scopes: []string{"mcp:write"},
	})
}

func dryRunMediaCtx(diarizeOn bool) context.Context {
	model := "off"
	if diarizeOn {
		model = "nemotron-3"
	}
	return runtimecfg.WithSnapshot(dryRunWriteCtx(), runtimecfg.Snapshot{
		"diarize.model":      model,
		"audio_events.model": "yamnet",
	})
}

func assertWould(t *testing.T, res *mcpsdk.CallToolResult, status string) map[string]any {
	t.Helper()
	got := toolObject(t, res)
	st, _ := got["status"].(string)
	if got["dry_run"] != true || st != status || !strings.HasPrefix(st, "would_") {
		t.Fatalf("status %q body %v", status, got)
	}
	return got
}

type dryRunML struct{ calls int }

func mockReadyAudioEvents(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"yamnet","ready":true,"fingerprint":"test"}]}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AUDIO_EVENTS_URL", srv.URL)
}

func (m *dryRunML) Enqueue(context.Context, plugin.Job) (string, error) {
	m.calls++
	return "job", nil
}

func (m *dryRunML) Requeue(context.Context, plugin.Job) (string, error) {
	m.calls++
	return "job", nil
}
