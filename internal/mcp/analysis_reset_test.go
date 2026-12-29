package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/analysisreset"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestRedoDryRunDoesNotReset(t *testing.T) {
	ctx := dryRunWriteCtx()
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	id, err := parseUUID(dryRunVideoID)
	if err != nil {
		t.Fatal(err)
	}
	path := "https://example.test/redo.mp4"
	video := &db.Video{ID: id, Media: "video", VideoPath: &path}
	handlers := []struct {
		name string
		kind string
		fn   func(context.Context, *mcpsdk.CallToolRequest, *redoAnalysisArgs) (*mcpsdk.CallToolResult, any, error)
	}{
		{"redo_transcript", "transcript", redoTranscript(nil)},
		{"redo_context", "context", redoContext(nil)},
		{"redo_audio", "audio", redoAudio(nil)},
	}
	for _, h := range handlers {
		if _, _, err := h.fn(context.Background(), nil, &redoAnalysisArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
			t.Fatalf("%s anon: %v", h.name, err)
		}
		if _, _, err := h.fn(read, nil, &redoAnalysisArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
			t.Fatalf("%s read: %v", h.name, err)
		}
		if _, _, err := h.fn(ctx, nil, &redoAnalysisArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
			t.Fatalf("%s nil db: %v", h.name, err)
		}
		if _, _, err := h.fn(ctx, nil, &redoAnalysisArgs{VideoID: "not-a-video", DryRun: true}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
			t.Fatalf("%s bad id: %v", h.name, err)
		}
	}

	writes := map[string]int{}
	load := func(context.Context, *db.DatabaseConnection, string) (*db.Video, error) {
		return video, nil
	}
	missing := func(context.Context, *db.DatabaseConnection, string) (*db.Video, error) {
		return nil, pgx.ErrNoRows
	}
	for _, h := range handlers {
		kind := h.kind
		reset := func(context.Context, *db.DatabaseConnection, *db.Video) (analysisreset.Result, error) {
			writes[kind]++
			return analysisreset.Result{Note: "cleared", Queued: []string{kind}}, errors.New("should not run on dry_run")
		}
		fn := runRedoAnalysis(nil, load, reset, kind)
		res, _, err := fn(ctx, nil, &redoAnalysisArgs{VideoID: dryRunVideoID, DryRun: true})
		if err != nil || writes[kind] != 0 {
			t.Fatalf("%s dry_run err=%v writes=%d", kind, err, writes[kind])
		}
		got := assertWould(t, res, wouldRedo)
		if got["video_id"] != dryRunVideoID || got["kind"] != kind {
			t.Fatalf("%s body=%v", kind, got)
		}
		if _, _, err = runRedoAnalysis(nil, missing, reset, kind)(ctx, nil, &redoAnalysisArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !errors.Is(err, pgx.ErrNoRows) || writes[kind] != 0 {
			t.Fatalf("%s missing err=%v writes=%d", kind, err, writes[kind])
		}
		if _, _, err = runRedoAnalysis(nil, func(context.Context, *db.DatabaseConnection, string) (*db.Video, error) {
			return nil, nil
		}, reset, kind)(ctx, nil, &redoAnalysisArgs{VideoID: dryRunVideoID, DryRun: true}); err == nil || !strings.Contains(err.Error(), "missing video") || writes[kind] != 0 {
			t.Fatalf("%s nil video err=%v writes=%d", kind, err, writes[kind])
		}
		if _, _, err = fn(ctx, nil, &redoAnalysisArgs{VideoID: dryRunVideoID}); err == nil || !strings.Contains(err.Error(), "should not run") || writes[kind] != 1 {
			t.Fatalf("%s write err=%v writes=%d", kind, err, writes[kind])
		}
		resetOK := func(context.Context, *db.DatabaseConnection, *db.Video) (analysisreset.Result, error) {
			writes[kind]++
			return analysisreset.Result{Note: "cleared", Queued: []string{kind}}, nil
		}
		res, _, err = runRedoAnalysis(nil, load, resetOK, kind)(ctx, nil, &redoAnalysisArgs{VideoID: dryRunVideoID})
		if err != nil || writes[kind] != 2 {
			t.Fatalf("%s ok err=%v writes=%d", kind, err, writes[kind])
		}
		body := toolObject(t, res)
		if body["dry_run"] == true || body["note"] != "cleared" {
			t.Fatalf("%s real=%v", kind, body)
		}
	}
}

// Hate Watch #209. The repair window is 1:00:03–1:04:27. Tests must not enqueue it.
const hateWatch209 = "a96fc970-186e-5f07-a188-dee857253359"

func TestRedoTranscriptRangeRegistered(t *testing.T) {
	ctx := context.Background()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerAnalysisResetTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "generic-agent", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var desc string
	for _, tool := range listed.Tools {
		if tool.Name == "redo_transcript_range" {
			desc = tool.Description
		}
	}
	if desc == "" || !strings.Contains(desc, "mcp:write") || !strings.Contains(desc, "dry_run") || !strings.Contains(desc, "would_repair") || !strings.Contains(desc, "kept outside the range") {
		t.Fatalf("description %q", desc)
	}
	var rollback string
	for _, tool := range listed.Tools {
		if tool.Name == "rollback_transcript_range" {
			rollback = tool.Description
		}
	}
	if rollback == "" || !strings.Contains(rollback, "mcp:write") || !strings.Contains(rollback, "dry_run") || !strings.Contains(rollback, "video_id") {
		t.Fatalf("rollback description %q", rollback)
	}
}

func TestRollbackTranscriptRangeDryRunDoesNotWrite(t *testing.T) {
	write := dryRunWriteCtx()
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	fn := rollbackTranscriptRange(nil)
	video := "11111111-1111-4111-8111-111111111111"
	if _, _, err := fn(context.Background(), nil, &rollbackTranscriptRangeArgs{VideoID: video}); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("anon %v", err)
	}
	_, _, err := fn(read, nil, &rollbackTranscriptRangeArgs{VideoID: video})
	if err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("preview without a snapshot returned %v", err)
	}
	off := false
	if _, _, err = fn(read, nil, &rollbackTranscriptRangeArgs{VideoID: video, DryRun: &off}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read write %v", err)
	}
	if _, _, err = fn(write, nil, &rollbackTranscriptRangeArgs{VideoID: "nope", DryRun: &off}); err == nil || !strings.Contains(err.Error(), "invalid video_id") {
		t.Fatalf("bad id %v", err)
	}
	if _, _, err = fn(write, nil, &rollbackTranscriptRangeArgs{VideoID: video, DryRun: &off, ExpectedHash: "abc"}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("restore %v", err)
	}
}

func TestRedoTranscriptRange(t *testing.T) {
	ctx := dryRunWriteCtx()
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	video := hateWatchVideo(t)
	var busy bool
	writes := 0
	var queued []db.EnqueueGenerationRetryParams
	load := func(context.Context, *db.DatabaseConnection, pgtype.UUID) (*db.TranscriptRangeStateRow, error) {
		return &db.TranscriptRangeStateRow{DurationSeconds: video.DurationSeconds, Busy: busy, Fingerprint: "fingerprint"}, nil
	}
	enqueue := func(_ context.Context, dbc *db.DatabaseConnection, arg *db.EnqueueGenerationRetryParams) (*db.MlJob, error) {
		if dbc != nil {
			t.Fatal("enqueue used a database")
		}
		writes++
		queued = append(queued, cloneRetry(arg))
		id, err := parseUUID("22222222-2222-2222-2222-222222222222")
		if err != nil {
			t.Fatal(err)
		}
		return &db.MlJob{ID: id}, nil
	}
	fn := runRedoTranscriptRange(nil, load, enqueue)
	clock := &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "1:00:03", End: "1:04:27", Instructions: "  keep the names  "}

	if _, _, err := fn(context.Background(), nil, clock); err == nil || !strings.Contains(err.Error(), "mcp:write") || writes != 0 {
		t.Fatalf("anon: %v writes=%d", err, writes)
	}
	if _, _, err := fn(read, nil, clock); err == nil || !strings.Contains(err.Error(), "mcp:write") || writes != 0 {
		t.Fatalf("read: %v writes=%d", err, writes)
	}
	if _, _, err := redoTranscriptRange(nil)(ctx, nil, &redoTranscriptRangeArgs{VideoID: "not-a-video", Start: "0", End: "10", DryRun: true}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	if _, _, err := redoTranscriptRange(nil)(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "1:00:03", End: "1:04:27", DryRun: true}); err == nil || !strings.Contains(err.Error(), "database unavailable") || writes != 0 {
		t.Fatalf("nil db: %v writes=%d", err, writes)
	}
	if _, err := transcription.QueueRangeRepair(ctx, nil, &db.EnqueueGenerationRetryParams{VideoID: video.ID}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatal(err)
	}

	long := &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "0", End: "1:00:01", DryRun: true}
	if _, _, err := fn(ctx, nil, long); err == nil || !strings.Contains(err.Error(), "3600") || writes != 0 {
		t.Fatalf("span: %v writes=%d", err, writes)
	}
	if _, _, err := fn(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: 0, End: 3600.1, DryRun: true}); err == nil || !strings.Contains(err.Error(), "3600") || writes != 0 {
		t.Fatalf("numeric span: %v writes=%d", err, writes)
	}
	if _, _, err := fn(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "1:04:27", End: "1:00:03", DryRun: true}); err == nil || !strings.Contains(err.Error(), "greater") || writes != 0 {
		t.Fatalf("order: %v writes=%d", err, writes)
	}
	if _, _, err := fn(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "00:61:00", End: "01:00:00", DryRun: true}); err == nil || !strings.Contains(err.Error(), "invalid time") || writes != 0 {
		t.Fatalf("clock: %v writes=%d", err, writes)
	}
	if _, _, err := fn(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "0", End: "10", Instructions: strings.Repeat("a", 4001), DryRun: true}); err == nil || !strings.Contains(err.Error(), "4000") || writes != 0 {
		t.Fatalf("instructions: %v writes=%d", err, writes)
	}

	short := *video
	dur := int32(10)
	short.DurationSeconds = &dur
	shortLoad := func(context.Context, *db.DatabaseConnection, pgtype.UUID) (*db.TranscriptRangeStateRow, error) {
		return &db.TranscriptRangeStateRow{DurationSeconds: short.DurationSeconds, Fingerprint: "fingerprint"}, nil
	}
	if _, _, err := runRedoTranscriptRange(nil, shortLoad, enqueue)(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "0", End: "11", DryRun: true}); err == nil || !strings.Contains(err.Error(), "duration") || writes != 0 {
		t.Fatalf("duration: %v writes=%d", err, writes)
	}
	missing := func(context.Context, *db.DatabaseConnection, pgtype.UUID) (*db.TranscriptRangeStateRow, error) {
		return nil, errors.New("video not found")
	}
	if _, _, err := runRedoTranscriptRange(nil, missing, enqueue)(ctx, nil, clock); err == nil || !strings.Contains(err.Error(), "not found") || writes != 0 {
		t.Fatalf("missing: %v writes=%d", err, writes)
	}
	if _, _, err := runRedoTranscriptRange(nil, func(context.Context, *db.DatabaseConnection, pgtype.UUID) (*db.TranscriptRangeStateRow, error) {
		return nil, nil
	}, enqueue)(ctx, nil, clock); err == nil || !strings.Contains(err.Error(), "not found") || writes != 0 {
		t.Fatalf("nil video: %v writes=%d", err, writes)
	}

	res, _, err := fn(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "1:00:03", End: "1:04:27", DryRun: true})
	if err != nil || writes != 0 {
		t.Fatalf("dry_run err=%v writes=%d", err, writes)
	}
	got := assertWould(t, res, "would_repair")
	if got["video_id"] != hateWatch209 || floatArg(t, got, "start") != 3603 || floatArg(t, got, "end") != 3867 {
		t.Fatalf("dry_run body=%v", got)
	}
	res, _, err = fn(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "3603", End: "3867", DryRun: true})
	if err != nil || writes != 0 {
		t.Fatalf("seconds dry_run err=%v writes=%d", err, writes)
	}
	got = assertWould(t, res, "would_repair")
	if floatArg(t, got, "start") != 3603 || floatArg(t, got, "end") != 3867 {
		t.Fatalf("seconds body=%v", got)
	}
	res, _, err = fn(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: 3603, End: 3867, DryRun: true})
	if err != nil || writes != 0 {
		t.Fatalf("numeric dry_run err=%v writes=%d", err, writes)
	}
	if floatArg(t, assertWould(t, res, "would_repair"), "end") != 3867 {
		t.Fatal(res)
	}
	exact := &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "0", End: "1:00:00", DryRun: true}
	if _, _, err = fn(ctx, nil, exact); err != nil || writes != 0 {
		t.Fatalf("exact hour err=%v writes=%d", err, writes)
	}

	res, _, err = fn(ctx, nil, clock)
	if err != nil || writes != 1 {
		t.Fatalf("queue err=%v writes=%d", err, writes)
	}
	body := toolObject(t, res)
	if body["dry_run"] == true || body["note"] != "The previous transcript is kept outside the range." || body["kind"] != plugin.KindTranscribe || body["repair_transcript"] != true {
		t.Fatalf("result=%v", body)
	}
	if body["video_id"] != hateWatch209 || floatArg(t, body, "start") != 3603 || floatArg(t, body, "end") != 3867 {
		t.Fatalf("result range=%v", body)
	}
	if strings.Contains(strings.ToLower(body["note"].(string)), "delet") {
		t.Fatalf("result claims a delete: %v", body)
	}
	if len(queued) != 1 || queued[0].Kind != plugin.KindTranscribe || !queued[0].RepairTranscript || queued[0].TranscriptHash != "fingerprint" || queued[0].RetryInstructions != "keep the names" {
		t.Fatalf("params=%+v", queued)
	}
	if queued[0].RangeStart == nil || queued[0].RangeEnd == nil || *queued[0].RangeStart != 3603 || *queued[0].RangeEnd != 3867 {
		t.Fatalf("range=%v %v", queued[0].RangeStart, queued[0].RangeEnd)
	}
	if !strings.HasPrefix(queued[0].PromptVersion, "repair-v1:") || len(queued[0].PromptVersion) <= len("repair-v1:") {
		t.Fatalf("prompt=%q", queued[0].PromptVersion)
	}
	if uuidString(queued[0].VideoID) != hateWatch209 {
		t.Fatal(uuidString(queued[0].VideoID))
	}

	res, _, err = fn(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "1:00:03", End: "1:04:27"})
	if err != nil || writes != 2 || queued[1].PromptVersion == queued[0].PromptVersion {
		t.Fatalf("second err=%v writes=%d prompts=%q %q", err, writes, queued[0].PromptVersion, queued[1].PromptVersion)
	}
	if toolObject(t, res)["note"] != "The previous transcript is kept outside the range." {
		t.Fatal(toolObject(t, res))
	}

	busy = true
	if _, _, err = fn(ctx, nil, clock); !errors.Is(err, transcription.ErrRangeBusy) || writes != 2 {
		t.Fatalf("busy err=%v writes=%d", err, writes)
	}
	busy = false
	if _, _, err = fn(ctx, nil, &redoTranscriptRangeArgs{VideoID: hateWatch209, Start: "1:00:03", End: "1:04:27", DryRun: true}); err != nil || writes != 2 {
		t.Fatalf("idle dry_run err=%v writes=%d", err, writes)
	}
}

func TestReplaceRangeKeepsOutsideRepairWindow(t *testing.T) {
	start, err := transcription.ParseRepairTime("1:00:03")
	if err != nil || start != 3603 {
		t.Fatalf("start %v %v", start, err)
	}
	end, err := transcription.ParseRepairTime("1:04:27")
	if err != nil || end != 3867 {
		t.Fatalf("end %v %v", end, err)
	}
	old := []captions.Cue{
		{Start: 3500, End: 3520, Text: "before the repair"},
		{Start: 3700, End: 3720, Text: "inside the repair"},
		{Start: 3900, End: 3920, Text: "after the repair"},
	}
	got := transcription.ReplaceRange(old, []captions.Cue{{Start: 3603, End: 3867, Text: "replaced"}}, start, end)
	var before, after, replaced bool
	for _, cue := range got {
		switch cue.Text {
		case "before the repair":
			before = cue.Start == 3500 && cue.End == 3520
		case "after the repair":
			after = cue.Start == 3900 && cue.End == 3920
		case "inside the repair":
			t.Fatalf("inside cue survived: %+v", got)
		case "replaced":
			replaced = cue.Start >= start && cue.End <= end
		default:
			t.Fatalf("unexpected cue %+v", cue)
		}
	}
	if !before || !after || !replaced || len(got) != 3 {
		t.Fatalf("spliced=%+v", got)
	}
}

func hateWatchVideo(t *testing.T) *db.Video {
	t.Helper()
	id, err := parseUUID(hateWatch209)
	if err != nil {
		t.Fatal(err)
	}
	dur := int32(7200)
	return &db.Video{
		ID:              id,
		Media:           "video",
		DurationSeconds: &dur,
		Title:           "#209- Escape From Alligator Alcatraz | Hate Watch with Devan Costa",
	}
}

func cloneRetry(arg *db.EnqueueGenerationRetryParams) db.EnqueueGenerationRetryParams {
	out := *arg
	if arg.RangeStart != nil {
		start := *arg.RangeStart
		out.RangeStart = &start
	}
	if arg.RangeEnd != nil {
		end := *arg.RangeEnd
		out.RangeEnd = &end
	}
	return out
}

func floatArg(t *testing.T, got map[string]any, key string) float64 {
	t.Helper()
	n, ok := got[key].(float64)
	if !ok {
		t.Fatalf("%s is %T (%v)", key, got[key], got[key])
	}
	return n
}
