package templates

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/internal/db"
)

func TestProcessingBrowserFixture(t *testing.T) {
	target := os.Getenv("PROCESSING_BROWSER_FIXTURE")
	if target == "" {
		t.Skip("opt-in offline processing visual fixture")
	}
	ctx := context.WithValue(context.Background(), ctxkeys.AccessLevel, "admin")
	fixtures := map[string]map[string]string{}
	for _, state := range []string{"unavailable", "missing", "queued", "running", "failed", "ready"} {
		assets := GeneratedAssets{SpeakersOn: true, SoundEventsOn: true, ClipJudgmentOn: true, VoiceProfilesEligible: true}
		assets.MediaUnavailable = state == "unavailable"
		video := VideoDetail{ID: "11111111-1111-1111-1111-111111111111", AssetStates: map[string]string{}, ActiveRegenScopes: map[string]bool{}}
		var jobs []*db.MlJob
		if state != "missing" && state != "unavailable" {
			status := state
			if state == "running" {
				status = "processing"
			}
			if state == "ready" || state == "failed" {
				status = "succeeded"
				assets.HasTranscript = true
				assets.Windows = 12
				assets.ShortCount = 4
				assets.RefinedShortCount = 4
				assets.HasSpeakers = true
				assets.SpeakerTurns = 11203
				assets.HasVoiceMatch = true
				assets.VoiceMatchCount = 3
				assets.HasSoundEvents = true
				assets.ClipJudgmentCount = 4
				assets.SpeechScoreCount = 24
				assets.HasFaces = true
				assets.FaceCount = 8
			}
			for _, kind := range []string{
				"transcribe", "audio_events", "diarize", "voice_match",
				"context_windows", "refine_boundaries", "clip_judgment",
				"speech_tone", "face_index",
			} {
				job := &db.MlJob{Kind: kind, Status: status, Attempts: 1, UpdatedAt: pgtype.Timestamptz{Time: time.Date(2026, 10, 15, 20, 0, 0, 0, time.UTC), Valid: true}}
				if kind == "context_windows" && state == "queued" {
					job.WaitReason = "dependency:audio_events"
				}
				if state == "failed" {
					switch kind {
					case "audio_events":
						job.Status = "failed"
						job.LastError = `audio_events HTTP 422: {"error":"The source audio could not be decoded"}`
					case "context_windows":
						job.Status = "queued"
						job.WaitReason = "dependency:audio_events"
					}
				}
				jobs = append(jobs, job)
			}
		}
		for _, scope := range []string{"thumbnail", "preview", "seek", "waveform", "streams"} {
			if state == "ready" {
				video.AssetStates[scope] = "ready"
			}
			video.ActiveRegenScopes[scope] = state == "queued" || state == "running"
		}
		var out, media bytes.Buffer
		if err := VideoProcessing(video.ID, jobs, nil, assets).Render(ctx, &out); err != nil {
			t.Fatal(err)
		}
		if err := videoRegenButtons(video).Render(ctx, &media); err != nil {
			t.Fatal(err)
		}
		fixtures[state] = map[string]string{"processing": out.String(), "assets": media.String()}
	}
	var before, after, hold, holdSaved bytes.Buffer
	row := &AdminAssetErrorRow{ID: "11111111-1111-1111-1111-111111111111", Title: "Fixture video", ErrorCount: 1, Errors: map[string]string{"seek": "Seek sheet generation failed"}}
	if err := AdminAssetHealthPanel(1, []*AdminAssetErrorRow{row}, "", "").Render(ctx, &before); err != nil {
		t.Fatal(err)
	}
	if err := AdminAssetHealthPanel(0, nil, "success", "Cleared asset errors for this video.").Render(ctx, &after); err != nil {
		t.Fatal(err)
	}
	if err := videoAutomationHold(VideoDetail{ID: row.ID}).Render(ctx, &hold); err != nil {
		t.Fatal(err)
	}
	if err := VideoAutomationHoldStatus([]byte(`{"kinds":["assets"],"reason":"fixture note"}`), "Automation settings saved.").Render(ctx, &holdSaved); err != nil {
		t.Fatal(err)
	}
	fixtures["actions"] = map[string]string{"assetBefore": before.String(), "assetAfter": after.String(), "holdBefore": hold.String(), "holdAfter": holdSaved.String()}
	dur := int32(3600)
	now := time.Date(2026, 10, 15, 20, 0, 0, 0, time.UTC)
	var consoleBuf bytes.Buffer
	consoleView := ProcessingConsoleView{
		Username:       "admin",
		CaptionSummary: "Archive captions · 142 ready · 8 no speech · 4 in the queue · 12 remaining · 1 paused or stopped · 2 need attention",
		CaptionCounts:  map[string]int64{"ready": 142, "no_speech": 8, "pending": 4, "missing": 12, "held": 1, "needs_attention": 2},
		ParkedCounts:   map[string]int64{"textcls": 7, "transcribe": 3},
		Health: []*db.MlRuntimeHealth{
			{Kind: "transcribe"},
			{Kind: "diarize"},
			{Kind: "context_windows", LastError: "weight file not installed"},
			{Kind: "vision"},
			{Kind: "voice_match"},
			{Kind: "audio_events"},
			{Kind: "textcls", LastError: "textcls runtime is down: connection refused", DownSince: pgtype.Timestamptz{Time: now, Valid: true}, VerifiedAt: pgtype.Timestamptz{Time: now.Add(-15 * time.Minute), Valid: true}},
		},
		MLJobs: []*db.ListRecentMLJobsRow{
			{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, VideoID: pgtype.UUID{Bytes: [16]byte{10}, Valid: true}, Kind: "transcribe", Status: "processing", Priority: 10, VideoTitle: "Late Night Stream #142 — Full VOD", DurationSeconds: &dur, Attempts: 1, CreatedAt: pgtype.Timestamptz{Time: now.Add(-6 * time.Minute), Valid: true}, UpdatedAt: pgtype.Timestamptz{Time: now, Valid: true}, Checkpoint: []byte(`{"message":"Captions 24:00–36:00 of 1:00:00","slice_end":2160,"slices_done":6,"slices_total":10,"percent":60,"device":"cuda","rtf":14.2}`)},
			{ID: pgtype.UUID{Bytes: [16]byte{2}, Valid: true}, VideoID: pgtype.UUID{Bytes: [16]byte{11}, Valid: true}, Kind: "context_windows", Status: "queued", Priority: 25, VideoTitle: "Interview Breakdown Episode 88", WaitReason: "dependency:diarize", Attempts: 1, CreatedAt: pgtype.Timestamptz{Time: now.Add(-12 * time.Minute), Valid: true}, UpdatedAt: pgtype.Timestamptz{Time: now, Valid: true}},
			{ID: pgtype.UUID{Bytes: [16]byte{3}, Valid: true}, VideoID: pgtype.UUID{Bytes: [16]byte{12}, Valid: true}, Kind: "audio_events", Status: "failed", Priority: 40, VideoTitle: "Corrupted Upload Clip", Attempts: 3, AttemptCapCount: 3, FailureCount: 3, LastError: `audio_events HTTP 422: {"error":"Audio WAV could not be decoded"}`, CreatedAt: pgtype.Timestamptz{Time: now.Add(-20 * time.Minute), Valid: true}, UpdatedAt: pgtype.Timestamptz{Time: now, Valid: true}},
			{ID: pgtype.UUID{Bytes: [16]byte{4}, Valid: true}, VideoID: pgtype.UUID{Bytes: [16]byte{13}, Valid: true}, Kind: "diarize", Status: "paused", Priority: 30, VideoTitle: "Town Hall Q&A Recording", Attempts: 1, CreatedAt: pgtype.Timestamptz{Time: now.Add(-30 * time.Minute), Valid: true}, UpdatedAt: pgtype.Timestamptz{Time: now, Valid: true}},
			{ID: pgtype.UUID{Bytes: [16]byte{5}, Valid: true}, VideoID: pgtype.UUID{Bytes: [16]byte{14}, Valid: true}, Kind: "clip_judgment", Status: "succeeded", Priority: 50, VideoTitle: "Morning News Desk Clip", Attempts: 1, CreatedAt: pgtype.Timestamptz{Time: now.Add(-45 * time.Minute), Valid: true}, UpdatedAt: pgtype.Timestamptz{Time: now, Valid: true}},
		},
		IngestJobs: []*db.ListActiveIngestActivityRow{
			{ID: pgtype.UUID{Bytes: [16]byte{20}, Valid: true}, Title: "Late Night Stream #142 — Full VOD", Scope: "seek", Status: "processing", Attempts: 1, SourceURL: "/videos/11111111-1111-1111-1111-111111111111?section=processing", UpdatedAt: pgtype.Timestamptz{Time: now, Valid: true}},
		},
	}
	if err := ProcessingConsole(consoleView).Render(WithMLGPUUsedMB(ctx, 11420), &consoleBuf); err != nil {
		t.Fatal(err)
	}
	fixtures["console"] = map[string]string{"page": consoleBuf.String()}
	raw, err := json.Marshal(fixtures)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
