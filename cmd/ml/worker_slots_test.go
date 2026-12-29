package main

import (
	"context"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestClaimSlotLimitCUDATranscribeIsSerial(t *testing.T) {
	got := claimSlotLimit([]string{"transcribe"}, 2, nil, "cuda", "")
	if got != 2 {
		t.Fatalf("cuda transcribe slots = %d, want 2", got)
	}
	got = claimSlotLimit([]string{"transcribe"}, 2, nil, "cpu", "")
	if got != 2 {
		t.Fatalf("cpu transcribe slots = %d, want 2", got)
	}
	got = claimSlotLimit([]string{"transcribe"}, 2, nil, "rocm", "cpu")
	if got != 2 {
		t.Fatalf("rocm transcribe slots = %d, want 2", got)
	}
}

func TestClaimSlotLimitMixedKindsDoNotCollapse(t *testing.T) {
	mixed := []string{"visual_index", "transcribe", "context_windows", "refine_boundaries"}
	if got := claimSlotLimit(mixed, 4, nil, "cuda", "cuda"); got != 4 {
		t.Fatalf("cuda mixed slots = %d, want 4", got)
	}
	if got := claimSlotLimit(mixed, 4, nil, "rocm", "cpu"); got != 4 {
		t.Fatalf("rocm mixed slots = %d, want 4", got)
	}
}

func TestClaimSlotLimitProcessingKindDoesNotBlockAnother(t *testing.T) {
	// ClaimMLJob counts processing rows per kind. A visual_index job at slot
	// limit 1 must not make claimSlotLimit return 1 for a different kind.
	if got := claimSlotLimit([]string{"visual_index"}, 4, nil, "cpu", "cpu"); got != 1 {
		t.Fatalf("visual_index slots=%d want 1", got)
	}
	if got := claimSlotLimit([]string{"refine_boundaries"}, 4, nil, "cuda", "cuda"); got != 4 {
		t.Fatalf("refine_boundaries slots=%d want 4; a processing visual_index job must not cap it", got)
	}
	if got := claimSlotLimit([]string{"audio_events"}, 0, nil, "cuda", "cuda"); got != 4 {
		t.Fatalf("audio_events slots=%d want default 4", got)
	}
	if got := claimSlotLimit([]string{"diarize"}, 5, nil, "cpu", "cuda"); got != 5 {
		t.Fatalf("cuda diarize slots=%d want 5", got)
	}
	if got := claimSlotLimit([]string{"diarize"}, 5, nil, "cuda", "rocm"); got != 5 {
		t.Fatalf("non-cuda diarize slots=%d want 5", got)
	}
	if got := claimSlotLimit([]string{"clip_judgment"}, 3, nil, "cpu", "cpu"); got != 1 {
		t.Fatalf("clip_judgment slots=%d want 1", got)
	}
	if got := claimSlotLimit([]string{"comment_classify"}, 3, nil, "cuda", "cuda"); got != 3 {
		t.Fatalf("comment_classify slots=%d want 3", got)
	}
	if got := claimSlotLimit([]string{"speech_tone"}, 1, nil, "cpu", "cpu"); got != 1 {
		t.Fatalf("speech_tone slots=%d want 1", got)
	}
	if got := claimSlotLimit([]string{"voice_match"}, 6, nil, "rocm", "cuda"); got != 6 {
		t.Fatalf("voice_match slots=%d want 6", got)
	}
}

func TestKindUsesGPU(t *testing.T) {
	if !kindUsesGPU("visual_index", "cpu", "cpu") || !kindUsesGPU("context_windows", "cpu", "cpu") || !kindUsesGPU("clip_judgment", "cpu", "cpu") || !kindUsesGPU("image_gen", "cpu", "cpu") {
		t.Fatal("visual_index, context_windows, clip_judgment, and image_gen always use the GPU lock")
	}
	if kindUsesGPU("transcribe", "cuda", "cuda") || kindUsesGPU("transcribe", "cpu", "cuda") || kindUsesGPU("transcribe", "rocm", "cpu") {
		t.Fatal("transcribe must not take the GPU lock")
	}
	if kindUsesGPU("diarize", "cpu", "cuda") || kindUsesGPU("diarize", "cuda", "cpu") || kindUsesGPU("diarize", "cuda", "rocm") {
		t.Fatal("diarize must not take the GPU lock")
	}
	if !kindUsesGPU("context_windows", "", "") {
		t.Fatal("context_windows keeps the GPU lock")
	}
	for _, kind := range []string{"refine_boundaries", "comment_classify", "speech_tone", "audio_events", "voice_match"} {
		if kindUsesGPU(kind, "cuda", "cuda") {
			t.Fatalf("%s must not take the GPU lock", kind)
		}
	}
}

func TestGPUAdmissionLetsCPURun(t *testing.T) {
	if !gpuAdmission.TryAcquire(1) {
		t.Fatal("GPU already in use")
	}
	cpuDone := make(chan struct{})
	go func() {
		_ = withGPUAdmission(context.Background(), "audio_events", func() error {
			close(cpuDone)
			return nil
		})
	}()
	select {
	case <-cpuDone:
	case <-time.After(time.Second):
		gpuAdmission.Release(1)
		t.Fatal("audio_events blocked on the GPU lock")
	}
	gpuDone := make(chan struct{})
	go func() {
		_ = withGPUAdmission(context.Background(), "clip_judgment", func() error {
			close(gpuDone)
			return nil
		})
	}()
	select {
	case <-gpuDone:
		gpuAdmission.Release(1)
		t.Fatal("clip_judgment ran while the GPU lock was held")
	case <-time.After(200 * time.Millisecond):
	}
	gpuAdmission.Release(1)
	select {
	case <-gpuDone:
	case <-time.After(time.Second):
		t.Fatal("clip_judgment did not run after GPU admission was released")
	}
}

func TestGPUAdmissionHonorsCancellationWhileBusy(t *testing.T) {
	if !gpuAdmission.TryAcquire(1) {
		t.Fatal("GPU already in use")
	}
	defer gpuAdmission.Release(1)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- withGPUAdmission(ctx, "clip_judgment", func() error { return nil })
	}()
	select {
	case err := <-done:
		if err != context.DeadlineExceeded {
			t.Fatalf("admission returned %v, want deadline exceeded", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled job still waiting for the GPU")
	}
	if !gpuKindBusy("visual_index", "", "") {
		t.Fatal("canceled waiter released another job's GPU slot")
	}
}

func TestCanceledJobSkipsHandler(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, kind := range []string{"audio_events", "visual_index"} {
		if err := withGPUAdmission(ctx, kind, func() error {
			t.Fatalf("started canceled %s handler", kind)
			return nil
		}); err != context.Canceled {
			t.Fatalf("%s returned %v, want cancellation", kind, err)
		}
	}
}

func TestGPUKindBusyWhenFree(t *testing.T) {
	if gpuKindBusy("visual_index", "cpu", "cpu") {
		t.Fatal("free GPU must not look busy")
	}
	if gpuKindBusy("refine_boundaries", "cuda", "cuda") {
		t.Fatal("refine_boundaries must not observe GPU admission")
	}
}

func TestGPUKindBusyLeavesOtherKindsClaimable(t *testing.T) {
	if !gpuAdmission.TryAcquire(1) {
		t.Fatal("GPU already in use")
	}
	defer gpuAdmission.Release(1)
	if !gpuKindBusy("visual_index", "cpu", "cpu") {
		t.Fatal("visual_index should see the GPU as busy")
	}
	if gpuKindBusy("refine_boundaries", "cuda", "cuda") {
		t.Fatal("refine_boundaries must not observe GPU admission")
	}
	if gpuKindBusy("transcribe", "cpu", "cuda") || gpuKindBusy("transcribe", "cuda", "cpu") {
		t.Fatal("transcribe must not observe GPU admission")
	}
	if gpuKindBusy("diarize", "cpu", "cuda") || gpuKindBusy("diarize", "cuda", "cpu") {
		t.Fatal("diarize must not observe GPU admission")
	}
}

func TestOtherGPUKinds(t *testing.T) {
	t.Setenv("ML_SKIP_KINDS", "")
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{
		"whisper.device": "cuda",
		"diarize.device": "cpu",
	})
	got := otherGPUKinds(ctx, "context_windows")
	want := []string{"clip_judgment", "face_index", "image_gen"}
	if len(got) != len(want) {
		t.Fatalf("other GPU kinds=%v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("other GPU kinds=%v want %v", got, want)
		}
	}
	t.Setenv("ML_SKIP_KINDS", "visual_index, transcribe")
	got = otherGPUKinds(ctx, "context_windows")
	if len(got) != 3 || got[0] != "clip_judgment" || got[1] != "face_index" || got[2] != "image_gen" {
		t.Fatalf("skipped kinds leaked into yield list: %v", got)
	}
	t.Setenv("ML_SKIP_KINDS", "")
	ctx = runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{
		"whisper.device": "cpu",
		"diarize.device": "cuda",
	})
	got = otherGPUKinds(ctx, "clip_judgment")
	want = []string{"context_windows", "face_index", "image_gen"}
	if len(got) != len(want) {
		t.Fatalf("cpu whisper other GPU kinds=%v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("cpu whisper other GPU kinds=%v want %v", got, want)
		}
	}
}

func TestAlignmentSlotsRespectBothLimits(t *testing.T) {
	for configured, want := range map[int32]int32{0: 2, 1: 1, 2: 2, 8: 2} {
		if got := claimSlotLimit([]string{"align_words"}, configured, nil, "cpu", "cpu"); got != want {
			t.Errorf("alignment limit for %d = %d, want %d", configured, got, want)
		}
	}
}
