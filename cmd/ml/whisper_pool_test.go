package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
)

func TestCUDAWithoutPoolNamesTheVideo(t *testing.T) {
	whisperPool.mu.Lock()
	prevBooting := whisperPool.booting
	prevProcs := whisperPool.procs
	whisperPool.booting = false
	whisperPool.procs = nil
	whisperPool.mu.Unlock()
	t.Cleanup(func() {
		whisperPool.mu.Lock()
		whisperPool.booting = prevBooting
		whisperPool.procs = prevProcs
		whisperPool.mu.Unlock()
	})
	_, _, err := generateCaptionsWithWhisperConfig(context.Background(), "video.mp4", "vid-1", t.TempDir(), whisperConfig{Device: "cuda"})
	if err == nil || !strings.Contains(err.Error(), "whisper pool is down for vid-1") {
		t.Fatalf("cuda without a pool: %v", err)
	}
	if !errors.Is(err, mlcore.ErrWaitingModel) {
		t.Fatalf("pool down should wait, not fail the caption: %v", err)
	}
}

func TestCUDAWhisperWithoutServerIsDown(t *testing.T) {
	status, last := classifyWhisperProbe("cuda", false, true, "pool=0 free_mb=1491 headroom_mb=0")
	if status != "down" || !strings.Contains(last, "pool has no server") || !strings.Contains(last, "free_mb=1491") {
		t.Fatalf("cuda cli is not a server: status=%s last=%q", status, last)
	}
	status, last = classifyWhisperProbe("cuda", true, false, "pool=1")
	if status != "up" || !strings.Contains(last, "pool=1") {
		t.Fatalf("serving pool: status=%s last=%q", status, last)
	}
	status, last = classifyWhisperProbe("cpu", false, true, "pool=0")
	if status != "up" {
		t.Fatalf("cpu cli: status=%s last=%q", status, last)
	}
	status, last = classifyWhisperProbe("cpu", false, false, "")
	if status != "down" || !strings.Contains(last, "whisper-cli") {
		t.Fatalf("missing cli: status=%s last=%q", status, last)
	}
}

func TestEnsureMeasuredDoesNotInventSize(t *testing.T) {
	p := newWhisperPool()
	p.procs = []*whisperProc{{dead: false}}
	prev := readFreeVRAM
	readFreeVRAM = func(context.Context) (int, bool) { return 0, false }
	t.Cleanup(func() { readFreeVRAM = prev })
	if p.ensureMeasured(context.Background()) {
		t.Fatal("measurement reported success")
	}
	if p.measuredMB != 0 {
		t.Fatalf("measuredMB = %d", p.measuredMB)
	}
}

func TestWhisperPoolTarget(t *testing.T) {
	if got := whisperPoolTarget(20000, 4096, 70, 1000, 4, "auto", false); got != 4 {
		t.Fatalf("auto pool = %d, want 4", got)
	}
	if got := whisperPoolTarget(6000, 4096, 70, 1000, 4, "auto", false); got != 1 {
		t.Fatalf("tight pool = %d, want 1", got)
	}
	if got := whisperPoolTarget(3000, 4096, 70, 1000, 4, "auto", false); got != 0 {
		t.Fatalf("no room = %d, want 0", got)
	}
	if got := whisperPoolTarget(20000, 4096, 70, 1000, 4, "2", false); got != 2 {
		t.Fatalf("explicit pool = %d, want 2", got)
	}
	if got := whisperPoolTarget(20000, 4096, 70, 1000, 4, "auto", true); got != 1 {
		t.Fatalf("workstation busy = %d, want 1", got)
	}
	if got := whisperHeadroomMB(3000, 4096); got != 0 {
		t.Fatalf("headroom = %d, want 0", got)
	}
	if got := whisperHeadroomMB(16000, 4096); got != 11904 {
		t.Fatalf("headroom = %d, want 11904", got)
	}
}

func TestSliceWhisperSeconds(t *testing.T) {
	if got := captionSliceSeconds(context.Background(), "cuda"); got != 900 {
		t.Fatalf("cuda unset = %v, want 900", got)
	}
	if got := captionSliceSeconds(context.Background(), "cpu"); got != 300 {
		t.Fatalf("cpu unset = %v, want 300", got)
	}
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"transcription.slice_seconds": 600})
	if got := captionSliceSeconds(ctx, "cuda"); got != 600 {
		t.Fatalf("cuda 600 = %v", got)
	}
	if got := captionSliceSeconds(ctx, "cpu"); got != 600 {
		t.Fatalf("cpu 600 = %v", got)
	}
	ctx = runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"transcription.slice_seconds": 10})
	if got := captionSliceSeconds(ctx, "cuda"); got != 60 {
		t.Fatalf("clamp low = %v, want 60", got)
	}
	ctx = runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"transcription.slice_seconds": 5000})
	if got := captionSliceSeconds(ctx, "cpu"); got != 1200 {
		t.Fatalf("clamp high = %v, want 1200", got)
	}
}

func TestSlicePlanCaptionWork(t *testing.T) {
	if transcription.SliceSeconds != 300 {
		t.Fatalf("SliceSeconds = %v, want 300", transcription.SliceSeconds)
	}
	plan, err := transcription.PlanCaptionWorkSlice(false, nil, 7200, 900)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mode != transcription.CaptionSlice || plan.Start != 0 || plan.End != 900 {
		t.Fatalf("plan = %+v, want slice 0..900", plan)
	}
}

func TestWhisperPoolInferencePostsVerboseJSON(t *testing.T) {
	var gotFormat string
	var noContext, maxContext string
	var gotFile bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/inference" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotFormat = r.FormValue("response_format")
		noContext, maxContext = r.FormValue("no_context"), r.FormValue("max_context")
		_, hdr, err := r.FormFile("file")
		gotFile = err == nil && hdr != nil && hdr.Size > 0
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"segments":[]}`)
	}))
	t.Cleanup(srv.Close)
	wav := filepath.Join(t.TempDir(), "slice.wav")
	if err := os.WriteFile(wav, []byte("RIFF"), 0o644); err != nil {
		t.Fatal(err)
	}
	output, err := postWhisperInference(context.Background(), srv.URL, wav, whisperConfig{Language: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if gotFormat != "verbose_json" || !gotFile || !strings.Contains(output, `"segments"`) {
		t.Fatalf("format=%q file=%v output=%q", gotFormat, gotFile, output)
	}
	if noContext != "" || maxContext != "" {
		t.Fatal("ordinary transcription unexpectedly reset context")
	}
	_, err = postWhisperInference(context.Background(), srv.URL, wav, whisperConfig{Language: "en", ResetTextContext: true})
	if err != nil || noContext != "true" || maxContext != "0" {
		t.Fatalf("range repair context: no_context=%q max_context=%q err=%v", noContext, maxContext, err)
	}
}
