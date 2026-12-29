package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
)

// TestBenchTranscribe measures real Whisper inference over the production
// slice planner and invocation path. It omits DB publication and lease time.
// Set REWIND_BENCH_FILE to opt in; it never connects to or writes to the DB.
func TestBenchTranscribe(t *testing.T) {
	videoPath := os.Getenv("REWIND_BENCH_FILE")
	if videoPath == "" {
		t.Skip("set REWIND_BENCH_FILE to run the Whisper benchmark")
	}
	if _, err := os.Stat(videoPath); err != nil {
		t.Fatalf("benchmark file: %v", err)
	}

	seconds := benchmarkSeconds(t)
	parallel := benchmarkParallel(t)
	cpuBaseline := os.Getenv("REWIND_BENCH_ASR_CPU") == "1"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	device := "cuda"
	if cpuBaseline {
		device = "cpu"
	}
	model := strings.TrimSpace(os.Getenv("REWIND_BENCH_MODEL"))
	if model == "" {
		model = strings.TrimSpace(os.Getenv("WHISPER_MODEL"))
	}
	if model == "" {
		model = "small"
	}
	serverArgs := os.Getenv("REWIND_BENCH_SERVER_ARGS")
	if serverArgs == "" {
		serverArgs = os.Getenv("WHISPER_SERVER_ARGS")
	}
	if serverArgs == "" {
		serverArgs = "-fa"
	}
	ctx = runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{
		"whisper.device":        device,
		"whisper.model":         model,
		"whisper.language":      benchmarkSetting("WHISPER_LANGUAGE", "en"),
		"whisper.task":          benchmarkSetting("WHISPER_TASK", "transcribe"),
		"whisper.threads":       benchmarkIntSetting("WHISPER_THREADS", 0),
		"whisper.timeout":       benchmarkIntSetting("WHISPER_TIMEOUT_SECONDS", 0),
		"whisper.server_args":   serverArgs,
		"whisper.ingest_device": "",
		"whisper.max_pool":      parallel,
		"whisper.pool_size":     strconv.Itoa(parallel),
	})
	var coldSetup time.Duration
	if !cpuBaseline {
		poolStarted := time.Now()
		startWhisperPool(ctx)
		defer stopWhisperPool()
		readyCtx, readyCancel := context.WithTimeout(ctx, 3*time.Minute)
		defer readyCancel()
		for {
			whisperPool.mu.Lock()
			ready, booting := whisperPool.readyCountLocked(), whisperPool.booting
			whisperPool.mu.Unlock()
			if ready > 0 && !booting {
				break
			}
			select {
			case <-readyCtx.Done():
				t.Fatalf("whisper pool did not become ready: %v", readyCtx.Err())
			case <-time.After(200 * time.Millisecond):
			}
		}
		coldSetup = time.Since(poolStarted)
	}
	poolReady := whisperPool.readyCount()
	cfg := loadWhisperConfig(ctx)
	cfg.Device = effectiveCaptionDevice(transcription.CPUPromptVersion, cfg.Device, "")
	sliceSeconds := captionSliceSeconds(ctx, cfg.Device)
	if sliceSeconds <= 0 {
		t.Fatalf("invalid slice length %v", sliceSeconds)
	}

	started := time.Now()
	var coverage [][2]float64
	var slices atomic.Int32
	var active atomic.Int32
	var maxParallel atomic.Int32
	var rtfTotal float64
	var wordCueTotal int
	var cueTotal int
	var wordInvalid int
	observedDevices := map[string]int{}
	var previousFinished time.Time
	var statsMu sync.Mutex
	for {
		limit := captionSliceConcurrency(cfg.Device, whisperPool.readyCount())
		plans := transcription.PlanCaptionBatch(coverage, seconds, sliceSeconds, limit)
		if len(plans) == 0 {
			break
		}
		err := runCaptionBatch(ctx, plans, limit, func(sliceCtx context.Context, plan transcription.CaptionPlan) error {
			n := active.Add(1)
			for old := maxParallel.Load(); n > old && !maxParallel.CompareAndSwap(old, n); old = maxParallel.Load() {
			}
			defer active.Add(-1)
			audioStart := plan.Start - transcription.LeadIn(plan.Start)
			if audioStart < 0 {
				audioStart = 0
			}
			outDir, err := os.MkdirTemp("", "rewind-transcribe-bench-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(outDir)
			sliceStats := &whisperRunStats{}
			sliceCfg := cfg
			sliceCfg.Stats = sliceStats
			sliceCfg.Timeout = sliceWhisperTimeout(plan.End-plan.Start, sliceCfg.Timeout)
			capPath, lang, err := generateCaptionsWithWhisperConfig(sliceCtx, videoPath, "benchmark", outDir, sliceCfg, audioStart, plan.End)
			if err != nil {
				return fmt.Errorf("transcribe slice %.0f-%.0f: %w", plan.Start, plan.End, err)
			}
			doc, err := readCaptionOutput(capPath, filepath.Join(outDir, "benchmark.captions."+lang+".vtt"))
			if err != nil {
				return fmt.Errorf("read captions %.0f-%.0f: %w", plan.Start, plan.End, err)
			}
			cues := transcription.SpanCues(doc.Cues, audioStart, plan.Start, plan.End)
			withWords, invalidWords := captionWordStats(cues, plan.End-plan.Start)
			finished := time.Now()
			statsMu.Lock()
			coverage = append(coverage, [2]float64{plan.Start, plan.End})
			count := slices.Add(1)
			rtfTotal += sliceStats.RTF
			wordCueTotal += withWords
			cueTotal += len(cues)
			wordInvalid += invalidWords
			observedDevices[sliceStats.Device]++
			gap := 0.0
			if !previousFinished.IsZero() {
				gap = finished.Sub(previousFinished).Seconds()
			}
			previousFinished = finished
			coveragePct := 0.0
			if len(cues) > 0 {
				coveragePct = float64(withWords) * 100 / float64(len(cues))
			}
			fmt.Printf("slice=%d start=%.0f end=%.0f completed_at=%s since_previous_completion_s=%.3f device=%s rtf=%.3f cues=%d cues_with_words=%d word_coverage_pct=%.1f invalid_words=%d parallel=%d\n", count, plan.Start, plan.End, finished.Format(time.RFC3339Nano), gap, sliceStats.Device, sliceStats.RTF, len(cues), withWords, coveragePct, invalidWords, n)
			statsMu.Unlock()
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(started)
	wall := elapsed.Seconds()
	rate := 0.0
	if wall > 0 {
		rate = seconds / wall
	}
	avgRTF := 0.0
	if slices.Load() > 0 {
		avgRTF = rtfTotal / float64(slices.Load())
	}
	wordCoverage := 0.0
	if cueTotal > 0 {
		wordCoverage = float64(wordCueTotal) * 100 / float64(cueTotal)
	}
	fmt.Printf("benchmark file=%s seconds=%.0f cold_setup_s=%.3f wall_s=%.3f x_real_time=%.2f slices=%d max_parallel=%d pool_cap=%d pool_ready=%d model=%s server_args=%q configured_device=%s observed_devices=%v avg_slice_rtf=%.3f cues=%d cues_with_words=%d word_coverage_pct=%.1f invalid_words=%d inference_only=true\n", filepath.Base(videoPath), seconds, coldSetup.Seconds(), wall, rate, slices.Load(), maxParallel.Load(), parallel, poolReady, cfg.Model, serverArgs, cfg.Device, observedDevices, avgRTF, cueTotal, wordCueTotal, wordCoverage, wordInvalid)
}

func benchmarkSetting(env, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(env)); value != "" {
		return value
	}
	return fallback
}

func benchmarkIntSetting(env string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(env))
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return n
}

func captionWordStats(cues []captions.Cue, duration float64) (cuesWithWords, invalidWords int) {
	for _, cue := range cues {
		if len(cue.Words) > 0 {
			cuesWithWords++
		}
		lastEnd := cue.Start
		for _, word := range cue.Words {
			if word.Start < cue.Start || word.End > cue.End || word.Start < 0 || word.End > duration || word.End <= word.Start || word.Start < lastEnd {
				invalidWords++
			}
			lastEnd = word.End
		}
	}
	return cuesWithWords, invalidWords
}

func benchmarkParallel(t *testing.T) int {
	t.Helper()
	if raw := os.Getenv("REWIND_BENCH_PARALLEL"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 4 {
			t.Fatalf("REWIND_BENCH_PARALLEL must be 1..4, got %q", raw)
		}
		return n
	}
	return 4
}

func benchmarkSeconds(t *testing.T) float64 {
	t.Helper()
	if value := os.Getenv("REWIND_BENCH_SECONDS"); value != "" {
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || n <= 0 {
			t.Fatalf("invalid REWIND_BENCH_SECONDS %q", value)
		}
		return n
	}
	return 1800
}
