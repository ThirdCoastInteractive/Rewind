package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/runner"
)

func TestVRAMAdmit(t *testing.T) {
	if err := admitFreeMB(3000, true, "whisper"); err != nil {
		t.Fatalf("3000 MB whisper: %v", err)
	}
	err := admitFreeMB(1000, true, "whisper")
	if !errors.Is(err, mlcore.ErrWaitingModel) {
		t.Fatalf("1000 MB whisper: %v", err)
	}
	if strings.Contains(err.Error(), "not installed") {
		t.Fatalf("waiting error must not say the model is missing: %q", err.Error())
	}
	const wantWhisper = "waiting_model: free VRAM is below 2048 MB"
	if err.Error() != wantWhisper {
		t.Fatalf("whisper wait = %q, want %q", err.Error(), wantWhisper)
	}

	if err := admitFreeMB(3000, true, "nemotron"); err != nil {
		t.Fatalf("3000 MB nemotron: %v", err)
	}
	err = admitFreeMB(1000, true, "nemotron")
	if err == nil || err.Error() != wantWhisper || strings.Contains(err.Error(), "not installed") {
		t.Fatalf("nemotron wait = %v", err)
	}

	if err := admitFreeMB(6000, true, "context"); err != nil {
		t.Fatalf("6000 MB context: %v", err)
	}
	err = admitFreeMB(4000, true, "context")
	if !errors.Is(err, mlcore.ErrWaitingModel) {
		t.Fatalf("4000 MB context: %v", err)
	}
	if strings.Contains(err.Error(), "not installed") {
		t.Fatalf("waiting error must not say the model is missing: %q", err.Error())
	}
	const wantContext = "waiting_model: free VRAM is below 5120 MB"
	if err.Error() != wantContext {
		t.Fatalf("context wait = %q, want %q", err.Error(), wantContext)
	}

	if err := admitFreeMB(0, false, "whisper"); err != nil {
		t.Fatalf("missing probe stopped whisper: %v", err)
	}
	if err := admitFreeMB(0, false, "context"); err != nil {
		t.Fatalf("missing probe stopped context: %v", err)
	}
}

func TestVRAMDecide(t *testing.T) {
	// 6000 loads whisper and nemotron, then cannot fit the 4B context budget.
	unpaid := runner.Decide(runner.Decision{
		FreeMB:           6000,
		SpeakerWavReady:  true,
		TranscriptDone:   true,
		ContextBatchLeft: true,
	})
	if !unpaid.LoadWhisper || unpaid.LoadContext {
		t.Fatalf("Decide(6000 unpaid) = %+v, want LoadWhisper and not LoadContext", unpaid)
	}

	// Already-loaded whisper and nemotron are not subtracted again.
	loaded := runner.Decide(runner.Decision{
		FreeMB:           19000,
		WhisperLoaded:    true,
		NemotronLoaded:   true,
		TranscriptDone:   true,
		ContextBatchLeft: true,
	})
	if loaded.LoadWhisper || !loaded.LoadContext {
		t.Fatalf("Decide(19000 loaded) = %+v, want LoadContext", loaded)
	}
	tight := runner.Decide(runner.Decision{
		FreeMB:           4000,
		WhisperLoaded:    true,
		NemotronLoaded:   true,
		TranscriptDone:   true,
		ContextBatchLeft: true,
	})
	if tight.LoadContext || !tight.WaitContext {
		t.Fatalf("Decide(4000 loaded) = %+v, want context wait", tight)
	}
}

func TestVRAMParseFreeMB(t *testing.T) {
	n, ok := parseFreeMB("19000\n")
	if !ok || n != 19000 {
		t.Fatalf("parse = %d %v", n, ok)
	}
	n, ok = parseFreeMB("  3000 \r\n8192\n")
	if !ok || n != 3000 {
		t.Fatalf("first gpu = %d %v", n, ok)
	}
	if _, ok := parseFreeMB(""); ok {
		t.Fatal("empty should fail")
	}
	if _, ok := parseFreeMB("N/A"); ok {
		t.Fatal("N/A should fail")
	}
}

func TestResidentContextModelSkipsColdVRAMCheck(t *testing.T) {
	// A nil or uncanaried Ollama still probes normally; a resident Ollama
	// skips demanding another 5120 MB on top of its loaded weights.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]string{"role": "assistant", "content": `{"ok":true}`},
		})
	}))
	t.Cleanup(srv.Close)
	hot := &mlcore.Ollama{BaseURL: srv.URL, HTTP: srv.Client()}
	if err := hot.Canary(context.Background(), "qwen3.5:4b", "sha256:hot"); err != nil {
		t.Fatal(err)
	}
	if err := admitContextModel(context.Background(), hot); err != nil {
		t.Fatalf("resident context model was rejected: %v", err)
	}
}
