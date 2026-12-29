package modelruntime

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/db"
)

func TestSidecarTestRequiresInferenceAndFingerprint(t *testing.T) {
	for _, response := range []struct {
		body string
		pass bool
	}{
		{`{"loaded":true,"fingerprint":"fixture"}`, false},
		{`{"inference":true}`, false},
		{`{"inference":true,"fingerprint":"fixture","device":"cpu"}`, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, response.body)
		}))
		t.Setenv("AUDIO_EVENTS_URL", srv.URL)
		var proof map[string]any
		err := sidecarModelOperation(context.Background(), &db.ModelOperation{Runtime: "audio_events", Model: "yamnet", Action: "test"}, "AUDIO_EVENTS_URL", "AUDIO_EVENTS_TOKEN", func(v any) { proof = v.(map[string]any) })
		srv.Close()
		if (err == nil) != response.pass || (proof["tested_revision"] == "fixture") != response.pass {
			t.Errorf("response %s: proof %v, err %v", response.body, proof, err)
		}
	}
}

func TestWhisperBackendProof(t *testing.T) {
	encode := []byte("whisper_print_timings:   encode time =  19.00 ms /  1 runs")
	if _, err := whisperTestBackend("cpu", nil); err == nil {
		t.Fatal("missing inference passed")
	}
	if _, err := whisperTestBackend("cuda", encode); err == nil {
		t.Fatal("silent CPU fallback passed as CUDA")
	}
	if device, err := whisperTestBackend("auto", encode); err != nil || device != "cpu" {
		t.Fatalf("expected CPU fallback, got %q %v", device, err)
	}
}

// Run inside an isolated ML image with a read-only model and no network.
func TestInstalledWhisperInference(t *testing.T) {
	model := os.Getenv("REWIND_TEST_WHISPER")
	if model == "" {
		t.Skip("set REWIND_TEST_WHISPER to the installed preset")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	hardware := detectHardware(ctx)
	device := os.Getenv("WHISPER_DEVICE")
	if device == "cuda" && len(hardware.GPUs) == 0 {
		t.Fatal("no GPU is visible to the ML worker")
	}
	var evidence map[string]any
	err := operate(ctx, nil, &db.ModelOperation{Runtime: "whisper", Model: model, Action: "test"}, func(v any) { evidence = v.(map[string]any) })
	if err != nil {
		t.Fatal(err)
	}
	if evidence["tested_revision"] == nil || (device != "auto" && evidence["tested_device"] != device) {
		t.Fatalf("incomplete backend evidence: %v", evidence)
	}
	t.Logf("hardware reports %d CPUs, %d GPUs. Inference confirmed on %v", hardware.CPUs, len(hardware.GPUs), evidence["tested_device"])
}
