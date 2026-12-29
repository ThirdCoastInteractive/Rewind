package main

import (
	"encoding/json"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

func TestBackgroundPassLeavesAFinishedTranscript(t *testing.T) {
	done := transcription.CaptionPlan{Mode: transcription.CaptionDone}
	if got := keepExplicitCaptionRerun(done, &db.MlJob{Priority: 10, PromptVersion: transcription.CPUPromptVersion}); got.Mode != transcription.CaptionDone {
		t.Fatalf("background pass: %+v", got)
	}
	if got := keepExplicitCaptionRerun(done, &db.MlJob{Priority: 10}); got.Mode != transcription.CaptionDone {
		t.Fatalf("asset regen: %+v", got)
	}
	if got := keepExplicitCaptionRerun(done, &db.MlJob{Priority: 10, PromptVersion: transcription.ReplacePromptVersion}); got.Mode != transcription.CaptionFull {
		t.Fatalf("captions click: %+v", got)
	}
}

func TestForcedCaptionPlanIgnoresSliverCoverage(t *testing.T) {
	slivers := make([]byte, 0)
	cues := make([]map[string]any, 0, 60)
	for i := 0; i < 60; i++ {
		start := float64(i) * 0.04
		cues = append(cues, map[string]any{"start": start, "end": start + 0.04, "text": "a"})
	}
	raw, err := json.Marshal(cues)
	if err != nil {
		t.Fatal(err)
	}
	slivers = raw
	tr := &db.VideoTranscript{Source: transcription.SourceYTAuto, Cues: slivers, Coverage: []byte(`[[0,3600]]`)}
	plan, err := forcedCaptionPlan(3600, 300, tr)
	if err != nil || plan.Mode != transcription.CaptionSlice || plan.Start != 0 || plan.End != 300 {
		t.Fatalf("sliver coverage planned %+v %v", plan, err)
	}
	progress := &db.VideoTranscript{Source: transcription.SourceWhisper, Cues: []byte(`[{"start":0,"end":20,"text":"hello"}]`), Coverage: []byte(`[[0,300]]`)}
	plan, err = forcedCaptionPlan(3600, 300, progress)
	if err != nil || plan.Mode != transcription.CaptionSlice || plan.Start != 300 {
		t.Fatalf("whisper progress planned %+v %v", plan, err)
	}
}

func TestCaptionPlanArgsKeepsSilentWindowCoverage(t *testing.T) {
	has, cov := captionPlanArgs([]byte(`[[0,1200]]`), "", []byte(`[]`), 29148)
	if !has || string(cov) != `[[0,1200]]` {
		t.Fatalf("silent window: has=%v cov=%s", has, cov)
	}
	plan, err := transcription.PlanCaptionWork(has, cov, 29148)
	if err != nil || plan.Mode != transcription.CaptionSlice || plan.Start != 1200 || plan.End != 1200+transcription.SliceSeconds {
		t.Fatalf("next slice: %+v %v", plan, err)
	}

	has, cov = captionPlanArgs(nil, "[no audio]", []byte(`[{"start":0,"end":1200,"text":"[no audio]"}]`), 29148)
	if has || cov != nil {
		t.Fatalf("placeholder row: has=%v cov=%v", has, cov)
	}
	plan, err = transcription.PlanCaptionWork(has, cov, 29148)
	if err != nil || plan.Mode != transcription.CaptionSlice || plan.Start != 0 || plan.End != transcription.SliceSeconds {
		t.Fatalf("placeholder should start over: %+v %v", plan, err)
	}

	has, cov = captionPlanArgs(nil, "hello", []byte(`[{"start":0,"end":29140,"text":"hello"}]`), 29148)
	if !has || len(cov) != 0 {
		t.Fatalf("complete speech: has=%v cov=%s", has, cov)
	}
	plan, err = transcription.PlanCaptionWork(has, cov, 29148)
	if err != nil || plan.Mode != transcription.CaptionDone {
		t.Fatalf("complete speech is done: %+v %v", plan, err)
	}

	has, cov = captionPlanArgs(nil, "hello", []byte(`[{"start":1200,"end":2399.8,"text":"hello"}]`), 29148)
	plan, err = transcription.PlanCaptionWork(has, cov, 29148)
	if err != nil || plan.Mode != transcription.CaptionSlice || plan.Start != 2399.8 || plan.End != 2399.8+transcription.SliceSeconds {
		t.Fatalf("wiped partial coverage: has=%v cov=%s plan=%+v err=%v", has, cov, plan, err)
	}
}
