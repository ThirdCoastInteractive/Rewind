package video_api

import (
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestWorkflowMappingsCoverAllActiveStages(t *testing.T) {
	cases := []struct {
		param string
		kind  string
		label string
	}{
		{"captions", plugin.KindTranscribe, "Captions"},
		{"events", plugin.KindAudioEvents, "Sound events"},
		{"speakers", plugin.KindDiarize, "Speakers"},
		{"voice-match", plugin.KindVoiceMatch, "Voice match"},
		{"context", plugin.KindContext, "Context"},
		{"boundaries", plugin.KindRefine, "Boundaries"},
		{"clip-judgment", plugin.KindClipJudgment, "Clip judgment"},
		{"speech-tone", plugin.KindSpeechTone, "Speech tone"},
		{"faces", "face_index", "Faces"},
	}
	for _, tc := range cases {
		if got := workflowKind(tc.param); got != tc.kind {
			t.Errorf("workflowKind(%q) = %q, want %q", tc.param, got, tc.kind)
		}
		if got := workflowLabel(tc.param); got != tc.label {
			t.Errorf("workflowLabel(%q) = %q, want %q", tc.param, got, tc.label)
		}
	}
}

func TestActiveWorkflowJobFindsQueuedAndProcessingOnly(t *testing.T) {
	parked := &db.MlJob{Kind: plugin.KindSpeechTone, Status: "queued", Priority: 420}
	jobs := []*db.MlJob{
		{Kind: plugin.KindSpeechTone, Status: "failed", Priority: 100},
		parked,
		{Kind: plugin.KindContext, Status: "succeeded", Priority: 100},
	}
	got := activeWorkflowJob(jobs, plugin.KindSpeechTone)
	if got != parked {
		t.Fatalf("activeWorkflowJob = %+v, want parked queued job", got)
	}
	if !workflowBusy(jobs, plugin.KindSpeechTone) {
		t.Fatal("workflowBusy should be true for queued job")
	}
	if activeWorkflowJob(jobs, plugin.KindContext) != nil {
		t.Fatal("succeeded job should not be active")
	}
}
