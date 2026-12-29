package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestSpeakerReliableFilter(t *testing.T) {
	turns := []analysistimeline.Turn{
		{Start: 0, End: 4, Speaker: "speaker_0"},
		{Start: 4, End: 8, Speaker: "speaker_1"},
		{Start: 8, End: 12, Speaker: "speaker_2"},
		{Start: 12, End: 16, Speaker: "speaker_3"},
		{Start: 16, End: 20, Speaker: "speaker_4"},
		{Start: 20, End: 24, Speaker: " speaker_5"},
		{Start: 24, End: 28, Speaker: "speaker_6"},
	}
	identities := map[string]speakeridentity.Identity{
		"speaker_0": {Speaker: "speaker_0", DisplayName: "Avery", CreatorID: "creator-avery"},
		"speaker_1": {Speaker: "speaker_1", DisplayName: "speaker_1"},
		"speaker_2": {Speaker: "speaker_2", DisplayName: "Guest", IsAuto: true, MatchScore: 0.4},
		"speaker_3": {Speaker: "speaker_3", DisplayName: "Host", IsAuto: true, MatchScore: 0.5},
		"speaker_4": {Speaker: "speaker_4", CreatorName: "Morgan"},
		"speaker_5": {Speaker: "speaker_5", DisplayName: "Sam", MatchScore: 0.25},
	}
	views, dropped := filterSpeakerTurns(turns, identities, 0, 0, true, nil)
	if dropped != 3 {
		t.Fatalf("dropped=%d views=%+v", dropped, views)
	}
	got := map[string]speakerTurnView{}
	for _, view := range views {
		got[view.SpeakerID] = view
	}
	if len(got) != 4 || got["speaker_0"].Person != "Avery" || got["speaker_0"].Confidence != 1 || got["speaker_0"].CreatorID != "creator-avery" {
		t.Fatalf("manual name %+v", got["speaker_0"])
	}
	if _, ok := got["speaker_1"]; ok {
		t.Fatal("label-only name was kept")
	}
	if _, ok := got["speaker_2"]; ok {
		t.Fatal("weak automatic match was kept")
	}
	if got["speaker_3"].Person != "Host" || got["speaker_3"].Confidence != 0.5 {
		t.Fatalf("floor match %+v", got["speaker_3"])
	}
	if got["speaker_4"].Person != "Morgan" || got["speaker_4"].Confidence != 1 {
		t.Fatalf("creator name %+v", got["speaker_4"])
	}
	if got["speaker_5"].Person != "Sam" || got["speaker_5"].Confidence != 0.25 || got["speaker_5"].SpeakerID != "speaker_5" {
		t.Fatalf("scored manual %+v", got["speaker_5"])
	}
	if _, ok := got["speaker_6"]; ok {
		t.Fatal("missing identity was kept")
	}

	ranged, dropped := filterSpeakerTurns(turns, identities, 3, 8, true, nil)
	if dropped != 1 || len(ranged) != 1 || ranged[0].SpeakerID != "speaker_0" {
		t.Fatalf("range dropped=%d views=%+v", dropped, ranged)
	}
	all, dropped := filterSpeakerTurns(turns, identities, 10, 10, false, nil)
	if dropped != 0 || len(all) != len(turns) {
		t.Fatalf("unfiltered dropped=%d n=%d", dropped, len(all))
	}
	if all[6].SpeakerID != "speaker_6" || all[6].Person != "" || all[6].Confidence != 0 {
		t.Fatalf("unknown turn %+v", all[6])
	}

	tags := speakerTagViews(identities, nil)
	if len(tags) != 6 || tags[0].SpeakerID != "speaker_0" || tags[0].Confidence != 1 || tags[2].Confidence != 0.4 {
		t.Fatalf("tags %+v", tags)
	}
}

func TestSpeakerCueAttachment(t *testing.T) {
	turns := []analysistimeline.Turn{
		{Start: 0, End: 10, Speaker: "speaker_0"},
		{Start: 10, End: 20, Speaker: "speaker_1"},
		{Start: 20, End: 30, Speaker: "speaker_2"},
	}
	identities := map[string]speakeridentity.Identity{
		"speaker_0": {Speaker: "speaker_0", DisplayName: "Avery", CreatorID: "c1"},
		"speaker_1": {Speaker: "speaker_1", DisplayName: "speaker_1"},
		"speaker_2": {Speaker: "speaker_2", DisplayName: "Guest", IsAuto: true, MatchScore: 0.4},
	}
	cues := []captions.Cue{
		{Start: 0, End: 4, Text: "hello"},
		{Start: 8, End: 12, Text: "boundary"},
		{Start: 20, End: 24, Text: "guess"},
		{Start: 40, End: 42, Text: "later"},
	}
	all := attachCueSpeakers(cues, turns, identities, false, nil)
	if len(all) != 4 {
		t.Fatalf("len=%d", len(all))
	}
	if all[0].SpeakerID != "speaker_0" || all[0].Person != "Avery" || all[0].Text != "hello" || all[0].Start != 0 || all[0].End != 4 {
		t.Fatalf("first %+v", all[0])
	}
	if all[1].SpeakerID != "" || all[1].Person != "" {
		t.Fatalf("boundary %+v", all[1])
	}
	if all[2].SpeakerID != "speaker_2" || all[2].Person != "" {
		t.Fatalf("auto %+v", all[2])
	}
	if all[3].SpeakerID != "" || all[3].Person != "" || all[3].Text != "later" {
		t.Fatalf("unmatched %+v", all[3])
	}
	raw, err := json.Marshal(all[0])
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["start"] != float64(0) || decoded["end"] != float64(4) || decoded["text"] != "hello" || decoded["speaker_id"] != "speaker_0" || decoded["person"] != "Avery" {
		t.Fatalf("json %s", raw)
	}
	kept := attachCueSpeakers(cues, turns, identities, true, nil)
	if len(kept) != 1 || kept[0].Text != "hello" || kept[0].Person != "Avery" || kept[0].SpeakerID != "speaker_0" {
		t.Fatalf("reliable %+v", kept)
	}
	if text := captions.PlainText(plainCues(kept)); text != "hello" {
		t.Fatalf("text %q", text)
	}
}

func TestSpeakerToolsRegisteredAndHiddenOnLive(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	for _, name := range []string{"get_speaker_turns", "list_speaker_tags", "list_creator_speakers"} {
		desc, ok := names[name]
		if !ok {
			t.Fatalf("missing %s", name)
		}
		if !strings.Contains(strings.ToLower(desc), "read-only") || !strings.Contains(desc, "not proof of identity") {
			t.Fatalf("%s description %q", name, desc)
		}
	}
	if desc := names["get_speaker_turns"]; !strings.Contains(desc, "reliable_only defaults to false") || strings.Contains(desc, "defaults to true") {
		t.Fatalf("description %q", desc)
	}
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	live := listedToolDescriptions(t, srv)
	for _, name := range []string{"get_speaker_turns", "list_speaker_tags", "list_creator_speakers"} {
		if _, ok := live[name]; ok {
			t.Fatalf("Live catalog exposed %s", name)
		}
	}
	if _, ok := live["get_transcript"]; !ok {
		t.Fatal("Live catalog hid get_transcript")
	}
}

func TestSpeakerToolsRejectBadIDsWithoutDB(t *testing.T) {
	ctx := context.Background()
	if _, _, err := getSpeakerTurns(nil)(ctx, nil, &speakerTurnArgs{VideoID: "nope"}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	if _, _, err := listSpeakerTags(nil)(ctx, nil, &speakerVideoArgs{VideoID: "nope"}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	if _, _, err := listCreatorSpeakers(nil)(ctx, nil, &creatorSpeakerArgs{CreatorID: "nope"}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	const id = "11111111-1111-1111-1111-111111111111"
	if _, _, err := getSpeakerTurns(nil)(ctx, nil, &speakerTurnArgs{VideoID: id}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatal(err)
	}
}

func TestSpeakerEnqueueAlreadyPresent(t *testing.T) {
	turns := []byte(`[{"start":0,"end":1.5,"speaker":"speaker_0"}]`)
	row := &db.GetSpeakerTurnsRow{Fingerprint: "model", SourceFingerprint: "media", Turns: turns}
	cases := []struct {
		name    string
		row     *db.GetSpeakerTurnsRow
		fp      string
		err     error
		want    bool
		wantErr bool
	}{
		{name: "current", row: row, fp: "media", want: true},
		{name: "other file", row: row, fp: "other", want: false},
		{name: "missing row", row: nil, fp: "media", err: pgx.ErrNoRows, want: false},
		{name: "empty fingerprint", row: row, fp: "", want: false},
		{name: "bad turns", row: &db.GetSpeakerTurnsRow{Fingerprint: "model", SourceFingerprint: "media", Turns: []byte(`[{"start":2,"end":1,"speaker":"speaker_0"}]`)}, fp: "media", want: false},
		{name: "query error", row: nil, fp: "media", err: errors.New("db down"), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := speakerTurnsAlreadyPresent(tc.row, tc.fp, tc.err)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got=%v err=%v", got, err)
			}
		})
	}
	video := &db.Video{Src: "https://example.test/watch", FileHash: stringPtr("abc")}
	if fp := speakerMediaFingerprint(video, ""); fp != "db-sha256:abc" {
		t.Fatalf("fingerprint %q", fp)
	}
	video.FileHash = nil
	if fp := speakerMediaFingerprint(video, "  "); fp != "source:https://example.test/watch" {
		t.Fatalf("source fingerprint %q", fp)
	}
}

func TestSpeakerEnqueueRegisteredAndHiddenOnLive(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	desc, ok := names["enqueue_speaker_turns"]
	if !ok {
		t.Fatal("missing enqueue_speaker_turns")
	}
	if !strings.Contains(desc, "mcp:write") || !strings.Contains(desc, "not proof of identity") || !strings.Contains(desc, "already_present") {
		t.Fatalf("description %q", desc)
	}
	for _, name := range []string{"get_speaker_turns", "list_speaker_tags", "list_creator_speakers"} {
		if _, ok := names[name]; !ok {
			t.Fatalf("missing %s", name)
		}
	}
	if _, ok := names["tag_person"]; !ok {
		t.Fatal("missing tag_person")
	}
	if _, listed := liveMCPToolAllowlist()["enqueue_speaker_turns"]; listed {
		t.Fatal("enqueue_speaker_turns is on the Live allowlist")
	}
	if _, listed := liveMCPToolAllowlist()["tag_person"]; listed {
		t.Fatal("tag_person is on the Live allowlist")
	}
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	live := listedToolDescriptions(t, srv)
	if _, ok := live["enqueue_speaker_turns"]; ok {
		t.Fatal("Live catalog exposed enqueue_speaker_turns")
	}
}

func TestSpeakerEnqueueRejectsWithoutDB(t *testing.T) {
	ctx := context.Background()
	const id = "11111111-1111-1111-1111-111111111111"
	if _, _, err := enqueueSpeakerTurns(nil)(ctx, nil, &enqueueMediaArgs{VideoID: id}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}
	readOnly := withToken(ctx, &db.APIToken{Scopes: []string{"mcp:read"}})
	if _, _, err := enqueueSpeakerTurns(nil)(readOnly, nil, &enqueueMediaArgs{VideoID: id}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatal(err)
	}
	write := withToken(ctx, &db.APIToken{Scopes: []string{"mcp:write"}})
	if _, _, err := enqueueSpeakerTurns(nil)(write, nil, nil); err == nil || !strings.Contains(err.Error(), "video_id") {
		t.Fatal(err)
	}
	if _, _, err := enqueueSpeakerTurns(nil)(write, nil, &enqueueMediaArgs{VideoID: "nope"}); err == nil || !strings.Contains(err.Error(), "invalid uuid") {
		t.Fatal(err)
	}
	if _, _, err := enqueueSpeakerTurns(nil)(write, nil, &enqueueMediaArgs{VideoID: id}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatal(err)
	}
}

func TestSpeakerReliableOnlyOmittedKeepsTurns(t *testing.T) {
	if reliableOnly(nil) {
		t.Fatal("omitted reliable_only should keep turns")
	}
	on := true
	off := false
	if !reliableOnly(&on) || reliableOnly(&off) {
		t.Fatal("explicit reliable_only was ignored")
	}
	turns := []analysistimeline.Turn{
		{Start: 0, End: 4, Speaker: "speaker_0"},
		{Start: 4, End: 8, Speaker: "speaker_1"},
	}
	identities := map[string]speakeridentity.Identity{
		"speaker_0": {Speaker: "speaker_0", DisplayName: "speaker_0"},
	}
	views, dropped := filterSpeakerTurns(turns, identities, 0, 0, reliableOnly(nil), nil)
	if dropped != 0 || len(views) != len(turns) {
		t.Fatalf("default dropped=%d n=%d", dropped, len(views))
	}
	views, dropped = filterSpeakerTurns(turns, identities, 0, 0, reliableOnly(&on), nil)
	if dropped != len(turns) || len(views) != 0 {
		t.Fatalf("reliable dropped=%d n=%d views=%+v", dropped, len(views), views)
	}
	note := speakerTurnsDropNote(true, len(views), dropped)
	if note == "" || !strings.Contains(note, "no stored name") || !strings.Contains(note, "name equals the raw label") || !strings.Contains(note, "below 0.5") {
		t.Fatalf("note %q", note)
	}
	if speakerTurnsDropNote(false, 0, dropped) != "" || speakerTurnsDropNote(true, 1, 1) != "" || speakerTurnsDropNote(true, 0, 0) != "" {
		t.Fatal("note should be set only when reliable_only drops every turn")
	}
}

func TestSpeakerVideoNotFound(t *testing.T) {
	if err := requireSpeakerVideo(nil, pgx.ErrNoRows); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal(err)
	}
	if err := requireSpeakerVideo(nil, nil); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal(err)
	}
	if err := requireSpeakerVideo(&db.Video{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := requireSpeakerVideo(nil, errors.New("db down")); err == nil || strings.Contains(err.Error(), "not found") {
		t.Fatalf("query error became not found: %v", err)
	}
}

func TestSpeakerTurnStatus(t *testing.T) {
	failed := []*db.MlJob{
		{Kind: "transcribe", Status: "succeeded"},
		{Kind: "diarize", Status: "failed"},
		{Kind: "diarize", Status: "queued"},
	}
	if got := speakerTurnStatus(false, 0, latestDiarizeJobStatus(failed)); got != "failed" {
		t.Fatalf("failed diarize with no turns: %s", got)
	}
	if got := speakerTurnStatus(false, 0, latestDiarizeJobStatus(nil)); got != "not_run" {
		t.Fatalf("no row and no failed job: %s", got)
	}
	newer := []*db.MlJob{{Kind: "diarize", Status: "queued"}, {Kind: "diarize", Status: "failed"}}
	if got := speakerTurnStatus(false, 0, latestDiarizeJobStatus(newer)); got != "not_run" {
		t.Fatalf("latest diarize is not failed: %s", got)
	}
	if got := speakerTurnStatus(true, 2, "failed"); got != "ready" {
		t.Fatalf("turns returned: %s", got)
	}
	if got := speakerTurnStatus(true, 0, "failed"); got != "ready" {
		t.Fatalf("usable turns filtered out: %s", got)
	}

	raw := []byte(`[{"start":0,"end":1.5,"speaker":"speaker_0"}]`)
	hasRow, usable, err := speakerTurnsStored(&db.GetSpeakerTurnsRow{Turns: raw}, nil)
	if err != nil || !hasRow || !usable {
		t.Fatalf("stored has=%v usable=%v err=%v", hasRow, usable, err)
	}
	bad := []byte(`[{"start":5,"end":1,"speaker":"speaker_0"},{"start":0,"end":4,"speaker":"speaker_1"}]`)
	var parsed []analysistimeline.Turn
	if err = json.Unmarshal(bad, &parsed); err != nil {
		t.Fatal(err)
	}
	if analysistimeline.Validate(&analysistimeline.Timeline{Turns: parsed}) == nil {
		t.Fatal("fixture should fail timeline validation")
	}
	hasRow, usable, err = speakerTurnsStored(&db.GetSpeakerTurnsRow{Turns: bad}, nil)
	if err != nil || !hasRow || !usable {
		t.Fatalf("bad interval hid the row has=%v usable=%v err=%v", hasRow, usable, err)
	}
	views, dropped, err := speakerTurnsFromLoad(speakeridentity.State{}, errors.New("validate diarized speaker turns: invalid speaker interval"), bad, 0, 0, false, nil)
	if err != nil || dropped != 0 || len(views) != 2 || views[1].SpeakerID != "speaker_1" {
		t.Fatalf("hidden turns n=%d dropped=%d err=%v views=%+v", len(views), dropped, err, views)
	}
	hasRow, usable, err = speakerTurnsStored(nil, pgx.ErrNoRows)
	if err != nil || hasRow || usable {
		t.Fatalf("missing row has=%v usable=%v err=%v", hasRow, usable, err)
	}
	if got := speakerTurnStatus(usable, 0, ""); got != "not_run" {
		t.Fatalf("no row status %s", got)
	}
	hasRow, usable, err = speakerTurnsStored(&db.GetSpeakerTurnsRow{Turns: []byte(`[]`)}, nil)
	if err != nil || !hasRow || usable {
		t.Fatalf("empty list has=%v usable=%v err=%v", hasRow, usable, err)
	}
	if got := speakerTurnStatus(usable, 0, latestDiarizeJobStatus(failed)); got != "failed" {
		t.Fatalf("empty list after failure: %s", got)
	}
	if _, _, err = speakerTurnsStored(nil, errors.New("db down")); err == nil {
		t.Fatal("expected query error")
	}
}

func TestSpeakerEnqueueResultWithoutJob(t *testing.T) {
	skipped := speakerEnqueueResult("vid", diarize.EnqueueOutcome{
		Kind: "diarize", Status: "skipped", Reason: "diarize job was not inserted", Priority: 100,
	})
	if skipped["queued"] != false || skipped["reason"] != "diarize job was not inserted" || skipped["job_id"] != "" || skipped["priority"] != 100 {
		t.Fatalf("skipped %+v", skipped)
	}
	if _, ok := skipped["prereq_jobs"].([]diarize.EnqueueOutcome); !ok {
		t.Fatalf("prereq %T", skipped["prereq_jobs"])
	}
	queued := speakerEnqueueResult("vid", diarize.EnqueueOutcome{
		Kind: "diarize", Status: "queued", JobID: "job-1", Priority: diarize.RunnablePriority,
		Prereq: []diarize.EnqueueOutcome{{Kind: "audio_events", Status: "queued", JobID: "audio-1", Priority: 100}},
	})
	if queued["queued"] != true || queued["job_id"] != "job-1" || queued["priority"] != diarize.RunnablePriority {
		t.Fatalf("queued %+v", queued)
	}
	prereq := queued["prereq_jobs"].([]diarize.EnqueueOutcome)
	if len(prereq) != 1 || prereq[0].Priority >= 200 || prereq[0].JobID != "audio-1" {
		t.Fatalf("prereq %+v", prereq)
	}
	again := speakerEnqueueResult("vid", diarize.EnqueueOutcome{Status: "already_queued", JobID: "job-2", Priority: 100, Kind: "diarize"})
	if again["queued"] != true || again["already_present"] != false {
		t.Fatalf("already queued %+v", again)
	}
	noID := speakerEnqueueResult("vid", diarize.EnqueueOutcome{Status: "queued", Priority: 100, Kind: "diarize"})
	if noID["queued"] != false {
		t.Fatal("queued without a job id")
	}
}

func TestSpeakerReadinessFromJobs(t *testing.T) {
	when := time.Date(2026, 10, 16, 1, 2, 3, 0, time.UTC)
	id := pgtype.UUID{Bytes: [16]byte{9}, Valid: true}
	got := speakerReadinessFromJobs([]*db.MlJob{
		{Kind: "transcribe", Status: "failed", LastError: "ignore"},
		{ID: id, Kind: "diarize", Status: "failed", LastError: " model missing ", UpdatedAt: pgtype.Timestamptz{Time: when, Valid: true}},
		{Kind: "diarize", Status: "queued", LastError: "older"},
	})
	if got["status"] != "failed" || got["error"] != "model missing" || got["failed_at"] != when.Format(time.RFC3339) || got["job_id"] == "" {
		t.Fatalf("%v", got)
	}
	none := speakerReadinessFromJobs(nil)
	if none["status"] != "not_run" || none["error"] != "" || none["job_id"] != "" || none["failed_at"] != "" {
		t.Fatalf("%v", none)
	}
	if _, ok := SpeakerReadiness(context.Background(), nil, id)["status"]; !ok {
		t.Fatal("missing status")
	}
}

func stringPtr(s string) *string { return &s }

func TestTranscriptSpeakerSpansStayScoped(t *testing.T) {
	var raw []transcriptCueIn
	err := json.Unmarshal([]byte(`[{"start":0,"end":3,"text":"yes maybe no","words":[{"start":0,"end":0.6,"w":"yes"},{"start":1,"end":1.3,"word":"maybe"},{"start":2,"end":2.5,"text":"no"}]}]`), &raw)
	if err != nil {
		t.Fatal(err)
	}
	state := speakeridentity.State{Turns: []analysistimeline.Turn{{Start: 0, End: 1.5, Speaker: "A"}, {Start: 1, End: 3, Speaker: "B"}}, Identities: map[string]speakeridentity.Identity{
		"A": {DisplayName: "Host", IsAuto: true, MatchScore: .82}, "B": {DisplayName: "Guess", IsAuto: true, MatchScore: .2}}}
	cues := cuesFromRich(raw)
	spoken := attachCueSpeakers(cues, state.Turns, state.Identities, false, nil)
	out := transcriptCuesForResponse(spoken, raw)
	if len(out) != 1 || out[0].SpeakerID != "" || out[0].Person != "" || len(out[0].Words) != 3 || len(out[0].Spans) != 3 {
		t.Fatalf("bad cue %+v", out)
	}
	spans := out[0].Spans
	if spans[0].Person != "Host" || spans[1].SpeakerID != "" || spans[1].Person != "" || spans[2].SpeakerID != "B" || spans[2].Person != "" {
		t.Fatalf("bad attribution %+v", spans)
	}
	if len(attachCueSpeakers(cues, state.Turns, state.Identities, true, nil)) != 0 {
		t.Fatal("mixed cue passed reliable-only filter")
	}
	for label, index := range map[string]int{"Host": 0, "B": 2, "Guess": -1} {
		split, keep := speakerSearchCues(cues, state, label)
		if len(split) != 3 || len(keep) != 3 || split[1].Text != "maybe" || split[2].Start != 2 {
			t.Fatal("split", split)
		}
		for i, matched := range keep {
			if matched != (i == index) {
				t.Errorf("speaker %s matched %+v", label, keep)
			}
		}
	}
}

func TestPooledTurnsNeverSupplyNames(t *testing.T) {
	turns := []analysistimeline.Turn{{Start: 0, End: 14, Speaker: "Host"}, {Start: 4, End: 9, Speaker: "Overflow", Pooled: true}}
	ids := map[string]speakeridentity.Identity{"Overflow": {Speaker: "Overflow", DisplayName: "Guest"}}
	all, dropped := filterSpeakerTurns(turns, ids, 4, 9, false, nil)
	if len(all) != 2 || !all[1].Pooled || all[1].Person != "" || all[1].Confidence != 0 || dropped != 0 {
		t.Fatalf("incorrect pool %+v", all)
	}
	known, dropped := filterSpeakerTurns(turns, ids, 4, 9, true, nil)
	if len(known) != 0 || dropped != 2 {
		t.Fatalf("kept a pooled voice %+v", known)
	}
	if len(speakeridentity.SpeakersInRange(turns, 0, 15)) != 1 {
		t.Fatal("pooled voice counted as one person")
	}
	if got := pickSpeakerReel(turns, "overflow", 4, nil); len(got) != 0 {
		t.Fatal("made a reel for unrelated speakers")
	}
	got := pickSpeakerReel(turns, "HOST", 4, nil)
	if len(got) != 2 || got[0].End != 4 || got[1].Start != 9 {
		t.Fatalf("reel includes crosstalk %+v", got)
	}
}
