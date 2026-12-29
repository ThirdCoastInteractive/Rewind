package main

import (
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

func TestVerifiedWhisperCoverageAllowsSparseSpeech(t *testing.T) {
	transcript := &db.VideoTranscript{Source: transcription.SourceWhisper, Text: "one announcement", Coverage: []byte(`[[0,600]]`)}
	if !verifiedWhisperCoverage(transcript, 600) {
		t.Fatal("a completed Whisper pass must count even when it found only a little speech")
	}
	transcript.Coverage = []byte(`[[0,30],[40,600]]`)
	if verifiedWhisperCoverage(transcript, 600) {
		t.Fatal("a gap in processing cannot be treated as silence")
	}
	transcript.Source = transcription.SourceYTAuto
	transcript.Coverage = []byte(`[[0,600]]`)
	if verifiedWhisperCoverage(transcript, 600) {
		t.Fatal("imported captions are not a verified Whisper pass")
	}
}

func TestEmptySuccessRejectsTinyCoverage(t *testing.T) {
	const duration = 3 * 60 * 60
	quarter := []byte(`[[0,27]]`)
	quarterCues := []byte(`[{"start":0,"end":27,"text":"welcome back"}]`)
	if transcriptResultDone(duration, quarter, "welcome back", quarterCues) {
		t.Fatal("0.25% coverage was done")
	}
	seven := []byte(`[[0,756]]`)
	sevenCues := []byte(`[{"start":0,"end":756,"text":"welcome back"}]`)
	if transcriptResultDone(duration, seven, "welcome back", sevenCues) {
		t.Fatal("7% coverage was done")
	}
	has, cov := captionPlanArgs(quarter, "welcome back", quarterCues, duration)
	if !has || string(cov) != string(quarter) {
		t.Fatalf("tiny coverage changed: has=%v cov=%s", has, cov)
	}
	plan, err := planThinCaptionWork(quarter, duration, transcription.SliceSeconds, quarterCues)
	if err != nil || plan.Mode != transcription.CaptionSlice || plan.Start != 27 {
		t.Fatalf("uncovered slice = %+v %v", plan, err)
	}

	// Ten minutes is under the long-file cutoff, so the old planner would
	// replace the file. A short prefix still has to continue after itself.
	short := 10 * 60.0
	shortCues := []byte(`[{"start":0,"end":30,"text":"welcome back"}]`)
	if transcriptResultDone(short, nil, "welcome back", shortCues) {
		t.Fatal("10 minute file with 30s of speech was done")
	}
	has, cov = captionPlanArgs(nil, "welcome back", shortCues, short)
	if !has || len(cov) == 0 {
		t.Fatal("empty thin coverage was treated as a finished row")
	}
	if !forceThinCaptionSlices(short, cov, "welcome back", shortCues) {
		t.Fatal("thin coverage did not force another slice")
	}
	plan, err = planThinCaptionWork(cov, short, transcription.SliceSeconds, shortCues)
	if err != nil || plan.Mode != transcription.CaptionSlice || plan.Start != 30 {
		t.Fatalf("10 minute uncovered slice = %+v cov=%s %v", plan, cov, err)
	}

	if transcriptSpeechTooThin(1000, []byte(`[[0,500]]`), "welcome back", []byte(`[{"start":0,"end":500,"text":"welcome back"}]`)) {
		t.Fatal("50% coverage was below the minimum")
	}
	if !transcriptSpeechTooThin(1000, []byte(`[[0,499]]`), "welcome back", []byte(`[{"start":0,"end":499,"text":"welcome back"}]`)) {
		t.Fatal("coverage under 50% was accepted")
	}

	silence := []byte(`[{"start":0,"end":600,"text":"[no audio]"}]`)
	if !transcriptResultDone(duration, nil, "[no audio]", silence) {
		t.Fatal("silent placeholder should stay done")
	}
	if forceThinCaptionSlices(duration, nil, "[no audio]", silence) {
		t.Fatal("silent placeholder should not be replanned")
	}
	if !transcriptResultDone(duration, []byte(`[[0,10800]]`), "", []byte(`[]`)) {
		t.Fatal("fully scanned silence should stay done")
	}
}
