package clipready

import (
	"slices"
	"testing"
)

func TestReadyDoesNotWaitForOptionalAudioEvents(t *testing.T) {
	gates := Gates{WantTranscript: true, WantAudio: true, WantDiarize: true}
	if ok, waiting := Ready(gates, Status{Transcript: "ready", Audio: "missing", Diarize: "queued"}); ok || !slices.Equal(waiting, []string{KindDiarize}) {
		t.Fatalf("ok=%v waiting=%v", ok, waiting)
	}
	ok, waiting := Ready(gates, Status{Transcript: "ready", Audio: "missing", Diarize: "ready"})
	if !ok || waiting != nil {
		t.Fatalf("ok=%v waiting=%v", ok, waiting)
	}

	gates.WantDiarize = false
	ok, waiting = Ready(gates, Status{Transcript: "ready", Audio: "missing", Diarize: "missing"})
	if !ok {
		t.Fatal("transcript alone should be enough when diarize is not required")
	}
}

func TestDefaultPolicyLeavesAudioEventsOptional(t *testing.T) {
	policy := DefaultPolicy()
	if policy.Wants(KindAudioEvents) || !policy.Wants(KindTranscribe) || !policy.Wants(KindDiarize) {
		t.Fatalf("unexpected default analyses: %+v", policy.Analyses)
	}
	gates := GatesFor(policy, true, true)
	if gates.WantAudio || !gates.WantDiarize {
		t.Fatalf("audio is optional and diarize is required by default: %+v", gates)
	}
}

func TestAnalysisStatus(t *testing.T) {
	if got := AnalysisStatus(true, "queued", "succeeded"); got != "queued" {
		t.Fatalf("rerun in queue: %s", got)
	}
	if got := AnalysisStatus(true, "", "succeeded"); got != "ready" {
		t.Fatalf("done: %s", got)
	}
	if got := AnalysisStatus(false, "", "failed"); got != "failed" {
		t.Fatalf("failed: %s", got)
	}
	if got := AnalysisStatus(false, "", ""); got != "missing" {
		t.Fatalf("missing: %s", got)
	}
}

func TestNormalizeAnalyses(t *testing.T) {
	got, err := NormalizeAnalyses([]string{" Diarize ", "audio_events", "nope"})
	if err == nil {
		t.Fatal("expected unknown analysis")
	}
	got, err = NormalizeAnalyses([]string{" diarize ", "transcribe", "audio_events", "transcribe"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{KindTranscribe, KindAudioEvents, KindDiarize}) {
		t.Fatalf("order %v", got)
	}
	if _, err = NormalizeAnalyses(nil); err == nil {
		t.Fatal("expected empty analyses to fail")
	}
}

func TestValidatePriority(t *testing.T) {
	if err := ValidatePriority(40); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePriority(0); err == nil {
		t.Fatal("expected 0 to fail")
	}
	if err := ValidatePriority(1001); err == nil {
		t.Fatal("expected 1001 to fail")
	}
}
