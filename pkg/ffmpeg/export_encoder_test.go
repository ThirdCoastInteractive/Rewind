package ffmpeg

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestExportEncoderOptionsKeepNonMP4Encoders(t *testing.T) {
	for _, format := range []string{"webm", "gif", "mp3"} {
		if got := ExportVideoOptions(format, "nvenc", "max"); len(got) != 0 {
			t.Errorf("ExportVideoOptions(%q) returned %d options", format, len(got))
		}
	}
	if got := ExportVideoOptions("", "cpu", "max"); len(got) != 0 {
		t.Fatalf("CPU mode returned GPU options: %v", got)
	}
	if got := ExportVideoOptions("mp4", "nvenc", "max"); len(got) != 0 {
		t.Fatalf("uncalibrated maximum-quality mode returned GPU options: %v", got)
	}
}

func TestResolveEncoderArgsDropsUnusedX264Options(t *testing.T) {
	input := []string{
		"-c:v", "libx264", "-threads", "8", "-crf", "21", "-preset", "medium", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "192k", "-ac", "2", "-ar", "48000",
		"-c:v", "h264_nvenc", "-preset", "p4", "-tune", "hq", "-rc", "vbr", "-cq", "21", "-b:v", "0",
		"-spatial-aq", "1", "-temporal-aq", "1", "-rc-lookahead", "8", "-profile:v", "high", "-pix_fmt", "yuv420p",
		"out.mp4",
	}
	run, cpu := ResolveEncoderArgs(input)
	runJoined := strings.Join(run, " ")
	for _, unwanted := range []string{"libx264", "-crf", "preset medium"} {
		if strings.Contains(runJoined, unwanted) {
			t.Errorf("run kept %q: %s", unwanted, runJoined)
		}
	}
	if strings.Count(runJoined, "-pix_fmt") != 1 {
		t.Errorf("run has %d -pix_fmt: %s", strings.Count(runJoined, "-pix_fmt"), runJoined)
	}
	for _, want := range []string{"-c:v h264_nvenc", "-preset p4", "-cq 21", "-pix_fmt yuv420p", "-threads 8", "-ar 48000"} {
		if !strings.Contains(runJoined, want) {
			t.Errorf("run missing %q: %s", want, runJoined)
		}
	}
	cpuJoined := strings.Join(cpu, " ")
	for _, want := range []string{"-c:v libx264", "-crf 21", "-preset medium", "-threads 8", "-ar 48000"} {
		if !strings.Contains(cpuJoined, want) {
			t.Errorf("cpu missing %q: %s", want, cpuJoined)
		}
	}
	for _, unwanted := range []string{"h264_nvenc", "-cq ", "-rc-lookahead", "-preset p4"} {
		if strings.Contains(cpuJoined, unwanted) {
			t.Errorf("cpu kept %q: %s", unwanted, cpuJoined)
		}
	}
	if strings.Count(cpuJoined, "-pix_fmt") != 1 {
		t.Errorf("cpu has %d -pix_fmt: %s", strings.Count(cpuJoined, "-pix_fmt"), cpuJoined)
	}
	again, _ := ResolveEncoderArgs(run)
	if !reflect.DeepEqual(again, run) {
		t.Fatalf("ResolveEncoderArgs changed a clean NVENC command: %#v", again)
	}
}

func TestCPURetryArgsRestoreExistingX264Settings(t *testing.T) {
	if got := CPURetryArgs([]string{"-c:v", "libx264", "-crf", "21"}); got != nil {
		t.Fatalf("CPU-only command should not have fallback args: %#v", got)
	}
	input := []string{"-c:v", "libx264", "-threads", "4", "-crf", "17", "-preset", "slow", "-c:v", "h264_nvenc", "-preset", "p7", "-tune", "hq", "-rc", "vbr", "-cq", "14", "-b:v", "0", "-spatial-aq", "1", "-temporal-aq", "1", "-rc-lookahead", "32", "-profile:v", "high", "out.mp4"}
	want := []string{"-c:v", "libx264", "-threads", "4", "-crf", "17", "-preset", "slow", "out.mp4"}
	if got := CPURetryArgs(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("CPURetryArgs() = %#v, want %#v", got, want)
	}
}

func TestNVENCFallbackOnlyForInitializationErrors(t *testing.T) {
	initErr := &Error{Stderr: "OpenEncodeSessionEx failed: no capable devices found"}
	if !IsNVENCInitializationError(initErr) {
		t.Fatal("NVENC initialization error was not classified")
	}
	if IsNVENCInitializationError(&Error{Stderr: "Error while filtering: Invalid argument"}) {
		t.Fatal("generic filter error was classified as NVENC initialization")
	}
	if shouldRetryCPU(context.Background(), errors.New("init failure"), true) {
		t.Fatal("unclassified error requested CPU retry")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if shouldRetryCPU(canceled, initErr, true) {
		t.Fatal("canceled job requested CPU retry")
	}
	if shouldRetryCPU(context.Background(), initErr, false) {
		t.Fatal("GPU error requested retry without CPU fallback")
	}
}

func TestProgressFallbackRetriesInitializationFailureAndPreservesCallbacks(t *testing.T) {
	attempts, starts, updates := 0, 0, 0
	start := func(_ context.Context, args []string, progress chan<- Progress) (*Process, error) {
		attempts++
		want := "gpu"
		if attempts == 2 {
			want = "cpu"
		}
		if args[0] != want {
			t.Fatalf("attempt %d args = %v, want %s", attempts, args, want)
		}
		frame := int64(0)
		if attempts > 1 {
			frame = 1
		}
		progress <- Progress{Frame: frame}
		close(progress)
		proc := &Process{done: make(chan struct{})}
		if attempts == 1 {
			proc.err = &Error{Stderr: "Cannot load libcuda.so.1"}
		}
		close(proc.done)
		return proc, nil
	}
	err := runWithEncoderRetry(context.Background(), []string{"gpu"}, []string{"cpu"}, start,
		func(*Process) error { starts++; return nil }, func(Progress) { updates++ })
	if err != nil {
		t.Fatalf("runWithEncoderRetry() error = %v", err)
	}
	if attempts != 2 || starts != 2 || updates != 2 {
		t.Fatalf("attempts/starts/updates = %d/%d/%d, want 2/2/2", attempts, starts, updates)
	}
}

func TestNVENCMemoryPressureRetriesSameQualityBeforeCPU(t *testing.T) {
	for _, failCount := range []int{1, 20} {
		attempts, waits, cpu := 0, 0, false
		start := func(_ context.Context, args []string, progress chan<- Progress) (*Process, error) {
			attempts++
			close(progress)
			p := &Process{done: make(chan struct{})}
			if args[0] == "cpu" {
				cpu = true
			} else if attempts <= failCount {
				p.err = &Error{Stderr: "CUDA_ERROR_OUT_OF_MEMORY: out of memory"}
			}
			close(p.done)
			return p, nil
		}
		err := runWithEncoderRetryWait(context.Background(), []string{"gpu", "p7", "cq16"}, []string{"cpu"}, start, nil, nil, func(context.Context) error { waits++; return nil })
		if err != nil {
			t.Fatal(err)
		}
		if failCount == 1 && (attempts != 2 || waits != 1 || cpu) {
			t.Fatalf("temporary pressure fell back: %d %d %v", attempts, waits, cpu)
		}
		if failCount == 20 && (attempts != 17 || waits != 15 || !cpu) {
			t.Fatalf("retry budget not bounded: %d %d %v", attempts, waits, cpu)
		}
	}
}

func TestNVENCPressureWaitHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	starts := 0
	start := func(_ context.Context, _ []string, progress chan<- Progress) (*Process, error) {
		starts++
		close(progress)
		p := &Process{done: make(chan struct{}), err: &Error{Stderr: "CUDA_ERROR_OUT_OF_MEMORY"}}
		close(p.done)
		return p, nil
	}
	err := runWithEncoderRetryWait(ctx, []string{"gpu"}, []string{"cpu"}, start, nil, nil, func(context.Context) error { cancel(); return ctx.Err() })
	if !errors.Is(err, context.Canceled) || starts != 1 {
		t.Fatalf("cancellation restarted encoder: %v, %d", err, starts)
	}
}

func TestProgressFallbackDoesNotRetryGenericErrorsOrCancellation(t *testing.T) {
	for _, test := range []struct {
		name   string
		err    error
		cancel bool
	}{
		{name: "generic", err: &Error{Stderr: "Invalid argument"}},
		{name: "cancelled nvenc", err: &Error{Stderr: "Cannot load libcuda.so.1"}, cancel: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if test.cancel {
				cancel()
			}
			attempts := 0
			start := func(_ context.Context, _ []string, progress chan<- Progress) (*Process, error) {
				attempts++
				close(progress)
				proc := &Process{done: make(chan struct{}), err: test.err}
				close(proc.done)
				return proc, nil
			}
			_ = runWithEncoderRetry(ctx, []string{"gpu"}, []string{"cpu"}, start, nil, nil)
			if test.cancel && attempts != 0 {
				t.Fatalf("canceled job started %d attempts", attempts)
			}
			if !test.cancel && attempts != 1 {
				t.Fatalf("generic error started %d attempts, want 1", attempts)
			}
		})
	}
}
