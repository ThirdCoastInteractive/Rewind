package main

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"time"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runner"
)

// freeVRAMMB reads the first GPU's free memory in MiB.
// Any probe failure returns 0, false. A missing probe must not stop a job.
func freeVRAMMB(ctx context.Context) (int, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probe, "nvidia-smi", "--query-gpu=memory.free", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return 0, false
	}
	return parseFreeMB(string(out))
}

func parseFreeMB(raw string) (int, bool) {
	i := 0
	for i < len(raw) && (raw[i] < '0' || raw[i] > '9') {
		i++
	}
	if i >= len(raw) {
		return 0, false
	}
	j := i
	for j < len(raw) && raw[j] >= '0' && raw[j] <= '9' {
		j++
	}
	n, err := strconv.Atoi(raw[i:j])
	if err != nil {
		return 0, false
	}
	return n, true
}

// admitModel lets a model start when free VRAM can hold it.
// A failed probe returns nil and does not claim the model is missing.
func admitModel(ctx context.Context, which string) error {
	free, ok := freeVRAMMB(ctx)
	return admitFreeMB(free, ok, which)
}

// admitContextModel checks VRAM only when the context model is not already
// resident in Ollama. Requiring another 5120 MB while the weights are loaded
// stalls follow-on context and clip-judgment jobs on 8-12 GB cards.
func admitContextModel(ctx context.Context, ollama *mlcore.Ollama) error {
	if ollama != nil && ollama.Resident() {
		return nil
	}
	return admitModel(ctx, "context")
}

// admitFreeMB is the probe-free decision. ok false means the reading is missing.
func admitFreeMB(free int, ok bool, which string) error {
	if !ok {
		return nil
	}
	switch which {
	case "whisper":
		// WhisperLoaded stays false: this reading is before the load.
		loads := runner.Decide(runner.Decision{FreeMB: free})
		if !loads.LoadWhisper {
			return waitingVRAM(runner.WhisperMB)
		}
	case "nemotron":
		// Free already excludes memory in use, so do not subtract Whisper again.
		loads := runner.Decide(runner.Decision{FreeMB: free, WhisperLoaded: true, SpeakerWavReady: true})
		if !loads.LoadNemotron {
			return waitingVRAM(runner.NemotronMB)
		}
	case "context":
		loads := runner.Decide(runner.Decision{
			FreeMB:           free,
			WhisperLoaded:    true,
			NemotronLoaded:   true,
			TranscriptDone:   true,
			ContextBatchLeft: true,
		})
		if !loads.LoadContext {
			return waitingVRAM(runner.ContextMB)
		}
	}
	return nil
}

func waitingVRAM(mb int) error {
	return fmt.Errorf("%w: free VRAM is below %d MB", mlcore.ErrWaitingModel, mb)
}

// usedVRAMMB reads memory.used on the first GPU, in MiB.
func usedVRAMMB(ctx context.Context) (int, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probe, "nvidia-smi", "--query-gpu=memory.used", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return 0, false
	}
	return parseFreeMB(string(out))
}

func loopGPUUsed(ctx context.Context, q *db.Queries) {
	if q == nil {
		return
	}
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	publish := func() {
		mb, ok := usedVRAMMB(ctx)
		if !ok {
			return
		}
		_ = q.SetGPUUsedMB(ctx, mb)
	}
	publish()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			publish()
		}
	}
}
