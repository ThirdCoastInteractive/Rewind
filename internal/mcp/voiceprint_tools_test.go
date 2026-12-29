package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/voicematch"
)

func TestVoiceprintCuratedEnrollmentDryRun(t *testing.T) {
	store := voiceprintFixture()
	ctx := voiceprintWriteCtx()
	call := enrollVoiceprint(store)
	args := &enrollVoiceprintArgs{PersonID: voiceprintPPP, VideoID: voiceprintA, Speaker: "speaker_3"}
	if _, _, err := call(ctx, nil, args); err != nil {
		t.Fatal(err)
	}
	store.PutVideo(voiceprintShort, []analysistimeline.Turn{{Start: 0, End: 50, Speaker: "speaker_3"}}, map[string]voicematch.ManualName{"speaker_3": {PersonID: voiceprintPPP}})
	args.VideoID = voiceprintShort
	args.DryRun = true
	args.SampleSpans = []voicematch.SampleSpan{{Start: 0, End: 8}, {Start: 10, End: 18}, {Start: 20, End: 28}, {Start: 32, End: 38}}
	got, _, err := call(ctx, nil, args)
	if err != nil {
		t.Fatal(err)
	}
	body := voiceprintJSON(t, got)
	if body["status"] != voicematch.StatusWouldEnroll || body["speech_seconds"] != 30.0 || body["minimum_speech_seconds"] != 30.0 || body["sample_count"] != 4.0 {
		t.Fatalf("unexpected dry-run output %v", body)
	}
	items, err := store.List(ctx, voiceprintPPP)
	if err != nil || len(items) != 1 || len(items[0].Videos) != 1 {
		t.Fatalf("dry run wrote data %v %v", items, err)
	}
	spans, ok := body["sample_spans"].([]any)
	if !ok || len(spans) != 4 || spans[3].(map[string]any)["start"] != 32.0 {
		t.Fatalf("preview dropped selected intervals %v", body)
	}
	args.DryRun = false
	got, _, err = call(ctx, nil, args)
	if err != nil {
		t.Fatal(err)
	}
	body = voiceprintJSON(t, got)
	if body["status"] != voicematch.StatusEnrolled || body["speech_seconds"] != 30.0 || body["sample_count"] != 4.0 {
		t.Fatalf("saved different intervals %v", body)
	}
	store.PutVideo(voiceprintShort, []analysistimeline.Turn{{Start: 0, End: 50, Speaker: "speaker_3"}}, nil)
	if _, _, err := call(ctx, nil, args); err != voicematch.ErrIneligible {
		t.Fatalf("missing manual label returned %v", err)
	}
	store.PutVideo(voiceprintShort, []analysistimeline.Turn{{Start: 0, End: 50, Speaker: "speaker_3"}}, map[string]voicematch.ManualName{"speaker_3": {PersonID: voiceprintPPP}})
	args.SampleSpans = []voicematch.SampleSpan{}
	if _, _, err := call(ctx, nil, args); err == nil {
		t.Fatal("empty selection fell back to whole speaker")
	}
	args.AssembleFragments = true
	args.SampleSpans = nil
	args.DryRun = true
	if _, _, err := call(ctx, nil, args); err == nil {
		t.Fatal("fragment mode fell back to whole track")
	}
	for i := 0; i < 20; i++ {
		start := float64(i) * 2.5
		args.SampleSpans = append(args.SampleSpans, voicematch.SampleSpan{Start: start, End: start + 2})
	}
	if _, _, err := call(ctx, nil, args); err != nil {
		t.Fatal(err)
	}
}

func TestVoiceprintToolsRegistered(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerVoiceprintTools(srv, nil)
	names := listedToolDescriptions(t, srv)
	enroll := names["enroll_voiceprint"]
	if !strings.Contains(enroll, "dry_run") || !strings.Contains(enroll, "mcp:write") || !strings.Contains(enroll, "3 samples") || !strings.Contains(enroll, "show creator") {
		t.Fatalf("enroll description %q", enroll)
	}
	list := names["list_voiceprints"]
	if !strings.Contains(strings.ToLower(list), "read-only") || !strings.Contains(list, "empty list") {
		t.Fatalf("list description %q", list)
	}
	relabel := names["relabel_speakers"]
	if !strings.Contains(relabel, "0.85") || !strings.Contains(relabel, "0.10") || !strings.Contains(relabel, "candidates") || !strings.Contains(relabel, "another video") || !strings.Contains(relabel, "dry_run") || !strings.Contains(relabel, "person_id is optional") {
		t.Fatalf("relabel description %q", relabel)
	}
}

func TestVoiceprintEnrollPartialDryRunAndHumanLabel(t *testing.T) {
	store := voiceprintFixture()
	ctx := voiceprintWriteCtx()
	short, _, err := enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{
		PersonID: voiceprintPPP, VideoID: voiceprintShort, SpeakerID: "speaker_3",
	})
	if err != nil {
		t.Fatal(err)
	}
	body := voiceprintJSON(t, short)
	if body["status"] != voicematch.StatusPartial || body["enrolled"] != false || body["sample_count"] != float64(2) {
		t.Fatalf("partial %#v", body)
	}
	if listed := voiceprintList(t, store, voiceprintPPP); len(listed) != 0 {
		t.Fatalf("partial wrote %#v", listed)
	}
	dry, _, err := enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{
		PersonID: voiceprintPPP, VideoID: voiceprintA, Speaker: "speaker_3", DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	body = voiceprintJSON(t, dry)
	if body["status"] != voicematch.StatusWouldEnroll || body["dry_run"] != true || body["enrolled"] != false || body["version"] != float64(1) {
		t.Fatalf("dry %#v", body)
	}
	if listed := voiceprintList(t, store, ""); len(listed) != 0 {
		t.Fatalf("dry run wrote %#v", listed)
	}
	if _, _, err = enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{
		PersonID: voiceprintPPP, VideoID: voiceprintA, Speaker: "speaker_4",
	}); err == nil || !strings.Contains(err.Error(), "human label would be replaced") {
		t.Fatal(err)
	}
	if _, _, err = enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{
		PersonID: voiceprintMissing, VideoID: voiceprintA, Speaker: "speaker_3",
	}); err == nil || err.Error() != "person not found" {
		t.Fatal(err)
	}
	if _, _, err = enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{
		PersonID: voiceprintShow, VideoID: voiceprintA, Speaker: "speaker_3",
	}); err == nil || !strings.Contains(err.Error(), "show creator") {
		t.Fatal(err)
	}
	enrolled, _, err := enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{
		PersonID: voiceprintPPP, VideoID: voiceprintA, SpeakerID: "speaker_3",
	})
	if err != nil {
		t.Fatal(err)
	}
	body = voiceprintJSON(t, enrolled)
	if body["enrolled"] != true || body["model"] != "resemblyzer" || body["voiceprint_id"] == "" {
		t.Fatalf("enrolled %#v", body)
	}
	other, _, err := enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{
		PersonID: voiceprintPPP, VideoID: voiceprintB, Speaker: "speaker_7",
	})
	if err != nil {
		t.Fatal(err)
	}
	otherBody := voiceprintJSON(t, other)
	if otherBody["voiceprint_id"] != body["voiceprint_id"] || otherBody["version"] != float64(2) {
		t.Fatalf("second profile %#v first %#v", otherBody, body)
	}
	listed := voiceprintList(t, store, voiceprintPPP)
	if len(listed) != 1 {
		t.Fatalf("list %#v", listed)
	}
	if empty := voiceprintList(t, store, voiceprintWarski); len(empty) != 0 {
		t.Fatalf("empty %#v", empty)
	}
}

func TestVoiceprintRelabelDryRunCandidatesAndScope(t *testing.T) {
	store := voiceprintFixture()
	ctx := voiceprintWriteCtx()
	if _, _, err := enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{PersonID: voiceprintPPP, VideoID: voiceprintA, Speaker: "speaker_3"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{PersonID: voiceprintWarski, VideoID: voiceprintE, Speaker: "speaker_4"}); err != nil {
		t.Fatal(err)
	}
	probe := make([]float64, voicematch.VectorDimensions)
	probe[0] = 1
	if err := store.PutProfileEmbedding(voiceprintPPP, probe); err != nil {
		t.Fatal(err)
	}
	warski := make([]float64, voicematch.VectorDimensions)
	warski[1] = 1
	if err := store.PutProfileEmbedding(voiceprintWarski, warski); err != nil {
		t.Fatal(err)
	}
	if err := store.PutSpeakerEmbedding(voiceprintB, "speaker_7", probe, 3, 16); err != nil {
		t.Fatal(err)
	}
	dry, _, err := relabelSpeakers(store)(ctx, nil, &relabelSpeakerArgs{
		PersonID: voiceprintPPP, VideoID: voiceprintB, SpeakerID: "speaker_7", DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	body := voiceprintJSON(t, dry)
	turns, _ := body["turns"].([]any)
	if body["status"] != voicematch.StatusWouldRelabel || body["stored"] != false || body["dry_run"] != true || len(turns) != 4 {
		t.Fatalf("dry %#v", body)
	}
	for _, item := range turns {
		turn := item.(map[string]any)
		if turn["video_id"] != voiceprintB || turn["speaker_id"] != "speaker_7" {
			t.Fatalf("turn %#v", turn)
		}
	}
	autoDry, _, err := relabelSpeakers(store)(ctx, nil, &relabelSpeakerArgs{
		VideoID: voiceprintB, Speaker: "speaker_7", DryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	autoBody := voiceprintJSON(t, autoDry)
	candidates, _ := autoBody["candidates"].([]any)
	if autoBody["status"] != voicematch.StatusWouldRelabel || autoBody["person_id"] != voiceprintPPP || autoBody["would_label"] != true || len(candidates) != 2 {
		t.Fatalf("all-profile dry-run %#v", autoBody)
	}
	if candidates[0].(map[string]any)["margin"] == nil {
		t.Fatalf("candidate margin missing: %#v", candidates)
	}
	if _, _, err = relabelSpeakers(store)(ctx, nil, &relabelSpeakerArgs{
		PersonID: voiceprintMissing, VideoID: voiceprintB, Speaker: "speaker_7",
	}); err == nil || err.Error() != "not found" {
		t.Fatal(err)
	}
	kept, _, err := relabelSpeakers(store)(ctx, nil, &relabelSpeakerArgs{
		PersonID: voiceprintPPP, VideoID: voiceprintC, Speaker: "speaker_3",
	})
	if err != nil {
		t.Fatal(err)
	}
	body = voiceprintJSON(t, kept)
	if body["status"] != voicematch.StatusUnchanged || body["stored"] != false || body["reason"] != "manual name stays" || body["changed_count"] != float64(0) {
		t.Fatalf("manual %#v", body)
	}
	closePPP := make([]float64, voicematch.VectorDimensions)
	closePPP[0], closePPP[1] = 1, 0.45
	closeWarski := make([]float64, voicematch.VectorDimensions)
	closeWarski[0], closeWarski[1] = 1, 0.70
	if err = store.PutProfileEmbedding(voiceprintPPP, closePPP); err != nil {
		t.Fatal(err)
	}
	if err = store.PutProfileEmbedding(voiceprintWarski, closeWarski); err != nil {
		t.Fatal(err)
	}
	if err = store.PutSpeakerEmbedding(voiceprintB, "speaker_1", probe, 3, 12); err != nil {
		t.Fatal(err)
	}
	ambiguous, _, err := relabelSpeakers(store)(ctx, nil, &relabelSpeakerArgs{
		PersonID: voiceprintPPP, VideoID: voiceprintB, Speaker: "speaker_1",
	})
	if err != nil {
		t.Fatal(err)
	}
	body = voiceprintJSON(t, ambiguous)
	candidates, _ = body["candidates"].([]any)
	if body["status"] != voicematch.StatusAmbiguous || body["stored"] != false || len(candidates) != 2 || body["changed_count"] != float64(0) {
		t.Fatalf("ambiguous %#v", body)
	}
}

func TestVoiceprintWriteScopeAndBadIDs(t *testing.T) {
	store := voicematch.NewMemory()
	if _, _, err := enrollVoiceprint(store)(context.Background(), nil, &enrollVoiceprintArgs{PersonID: voiceprintPPP, VideoID: voiceprintA, Speaker: "speaker_3", DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	if _, _, err := relabelSpeakers(store)(read, nil, &relabelSpeakerArgs{PersonID: voiceprintPPP, VideoID: voiceprintA, Speaker: "speaker_3", DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}
	ctx := voiceprintWriteCtx()
	if _, _, err := enrollVoiceprint(store)(ctx, nil, &enrollVoiceprintArgs{PersonID: "nope", VideoID: voiceprintA, Speaker: "speaker_3"}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	if _, _, err := listVoiceprints(store)(ctx, nil, &listVoiceprintArgs{PersonID: "nope"}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	listed, _, err := listVoiceprints(store)(context.Background(), nil, &listVoiceprintArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if body := voiceprintJSON(t, listed); len(body["voiceprints"].([]any)) != 0 {
		t.Fatalf("list %#v", body)
	}
	if _, _, err = enrollVoiceprint(voicematch.NewDBStore(nil))(ctx, nil, &enrollVoiceprintArgs{PersonID: voiceprintPPP, VideoID: voiceprintA, Speaker: "speaker_3"}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatal(err)
	}
}

const (
	voiceprintPPP     = "11111111-1111-4111-8111-111111111111"
	voiceprintWarski  = "22222222-2222-4222-8222-222222222222"
	voiceprintShow    = "33333333-3333-4333-8333-333333333333"
	voiceprintMissing = "44444444-4444-4444-8444-444444444444"
	voiceprintA       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1"
	voiceprintB       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2"
	voiceprintC       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3"
	voiceprintE       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa5"
	voiceprintShort   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa4"
)

func voiceprintFixture() *voicematch.Memory {
	store := voicematch.NewMemory()
	store.PutPerson(voiceprintPPP, "PPP")
	store.PutPerson(voiceprintWarski, "Warski")
	store.PutShowCreator(voiceprintShow)
	store.PutVideo(voiceprintA, append(voiceprintTurns("speaker_3", 3, 4), voiceprintTurns("speaker_4", 3, 4)...), map[string]voicematch.ManualName{
		"speaker_4": {PersonID: voiceprintWarski, Name: "Warski"},
	})
	store.PutVideo(voiceprintB, append(voiceprintTurns("speaker_7", 4, 4), voiceprintTurns("speaker_1", 3, 4)...), nil)
	store.PutVideo(voiceprintC, voiceprintTurns("speaker_3", 3, 4), map[string]voicematch.ManualName{
		"speaker_3": {PersonID: voiceprintWarski, Name: "Warski"},
	})
	store.PutVideo(voiceprintE, voiceprintTurns("speaker_4", 3, 4), nil)
	store.PutVideo(voiceprintShort, voiceprintTurns("speaker_3", 2, 10), nil)
	return store
}

func voiceprintTurns(speaker string, n int, seconds float64) []analysistimeline.Turn {
	turns := make([]analysistimeline.Turn, n)
	for i := 0; i < n; i++ {
		start := float64(i) * (seconds + 1)
		turns[i] = analysistimeline.Turn{Start: start, End: start + seconds, Speaker: speaker}
	}
	return turns
}

func voiceprintWriteCtx() context.Context {
	return withToken(context.Background(), &db.APIToken{
		UserID: pgtype.UUID{Bytes: uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"), Valid: true},
		Scopes: []string{"mcp:write"},
	})
}

func voiceprintJSON(t *testing.T, res *mcpsdk.CallToolResult) map[string]any {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("empty tool result")
	}
	text, ok := res.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("content %T", res.Content[0])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func voiceprintList(t *testing.T, store voicematch.Store, personID string) []any {
	t.Helper()
	res, _, err := listVoiceprints(store)(context.Background(), nil, &listVoiceprintArgs{PersonID: personID})
	if err != nil {
		t.Fatal(err)
	}
	body := voiceprintJSON(t, res)
	list, _ := body["voiceprints"].([]any)
	return list
}
