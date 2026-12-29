package modelruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/vision"
)

func TestSubjectModelInstallForwardsExplicitLicense(t *testing.T) {
	if !ManagedVisionModel(vision.SubjectModel) || ManagedVisionModel(vision.FaceModel) {
		t.Fatal("incorrect mutable vision presets")
	}
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-vision-token" || r.URL.Path != "/v1/models/manage" {
			t.Error("incorrect vision operation request")
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	t.Setenv("VISION_URL", server.URL)
	t.Setenv("VISION_TOKEN", "fixture-vision-token")
	for _, accepted := range []bool{true, false} {
		options, _ := json.Marshal(map[string]bool{"accept_license": accepted})
		op := &db.ModelOperation{Runtime: "vision", Model: vision.SubjectModel, Action: "install", Options: options}
		if err := sidecarModelOperation(context.Background(), op, "VISION_URL", "VISION_TOKEN", nil); err != nil {
			t.Fatal(err)
		}
		if received["accept_subject_license"] != accepted || received["model"] != vision.SubjectModel {
			t.Fatalf("unexpected vision installation request: %+v", received)
		}
	}
}

func TestAudioEventModelOperationUsesAuthenticatedSidecar(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.URL.Path != "/v1/models/manage" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fixture-audio-token" {
			t.Errorf("incorrect sidecar request: %s %s", r.Method, r.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["model"] != "yamnet" || payload["action"] != "install" {
			t.Errorf("incorrect model operation: %v, %v", payload, err)
		}
		fmt.Fprint(w, `{"status":"completed"}`)
	}))
	defer server.Close()
	t.Setenv("AUDIO_EVENTS_URL", server.URL)
	t.Setenv("AUDIO_EVENTS_TOKEN", "fixture-audio-token")
	if err := sidecarModelOperation(context.Background(), &db.ModelOperation{Runtime: "audio_events", Model: "yamnet", Action: "install"}, "AUDIO_EVENTS_URL", "AUDIO_EVENTS_TOKEN", nil); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("explicit operation did not reach audio-event sidecar")
	}
}

func TestConcurrentLeasesAndReleaseOnce(t *testing.T) {
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"ml.concurrent": 2})
	first, err := Acquire(ctx, "fixture-one")
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	second, err := Acquire(ctx, "fixture-two")
	if err != nil {
		t.Fatal(err)
	}
	defer second()
	if _, err = Acquire(ctx, "fixture-three"); err == nil {
		t.Fatal("capacity exceeded")
	}
	first()
	first()
	if Active()["fixture-two"] != 1 {
		t.Fatal("another task's lease changed")
	}
	third, err := Acquire(ctx, "fixture-three")
	if err != nil {
		t.Fatal(err)
	}
	third()
}

func TestNativeToolStreamAndDisconnect(t *testing.T) {
	for _, done := range []bool{true, false} {
		t.Run(fmt.Sprint(done), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+Token() {
					t.Error("missing internal authentication")
				}
				fmt.Fprintln(w, `{"message":{"role":"assistant","tool_calls":[{"function":{"name":"search_library","arguments":{"query":"Adam"}}}]}}`)
				if done {
					fmt.Fprintln(w, `{"done":true,"message":{"content":""}}`)
				}
			}))
			defer server.Close()
			t.Setenv("ML_CONTROL_URL", server.URL)
			t.Setenv("ML_CONTROL_TOKEN", "fixture")
			result, err := Chat(context.Background(), ChatRequest{Model: "fixture"}, nil)
			if done && (err != nil || len(result.ToolCalls) != 1) {
				t.Fatalf("native tool lost: %v %v", result, err)
			}
			if !done && err == nil {
				t.Fatal("incomplete response accepted")
			}
		})
	}
}

func TestInferenceCancellation(t *testing.T) {
	cancelled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"message":{"content":"started"}}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(cancelled)
	}))
	defer server.Close()
	t.Setenv("ML_CONTROL_URL", server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := Chat(ctx, ChatRequest{Model: "fixture"}, func(Chunk) error { cancel(); return nil })
	if err == nil {
		t.Fatal("cancelled inference succeeded")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("provider did not receive cancellation")
	}
}

func TestPendingLoadsReserveResidencyAndAliases(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ps" {
			t.Errorf("unexpected eviction: %s", r.URL.Path)
		}
		fmt.Fprintln(w, `{"models":[]}`)
	}))
	defer server.Close()
	t.Setenv("OLLAMA_HOST", server.URL)
	a, err := AcquireOllama(context.Background(), "pending:latest")
	if err != nil {
		t.Fatal(err)
	}
	defer a()
	b, err := AcquireOllama(context.Background(), "pending")
	if err != nil {
		t.Fatal(err)
	}
	defer b()
	if Active()["pending"] != 2 || reservations["pending"] != 2 {
		t.Fatal("alias bypassed shared reservation")
	}
	a()
	b()
	if len(reservations) != 0 {
		t.Fatal("reservation leaked")
	}
}

func TestLiveCapacityOverridesOldRunSnapshot(t *testing.T) {
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"ml.concurrent": 100})
	a, err := Acquire(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	defer a()
	b, err := Acquire(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	defer b()
	if release, err := Acquire(ctx, "three"); err == nil {
		release()
		t.Fatal("stale run configuration bypassed live admission limit")
	}
}
