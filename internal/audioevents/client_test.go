package audioevents

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestValidateResult(t *testing.T) {
	valid := Result{
		Fingerprint: "model-digest", Coverage: Coverage{Start: 0, End: 30},
		Events: []Event{{Kind: "laughter", Start: 1, End: 2, ScorePeak: .9, ScoreMean: .6}},
	}
	if err := Validate(valid); err != nil {
		t.Fatalf("valid result rejected: %v", err)
	}
	cases := []struct {
		name string
		edit func(*Result)
	}{
		{"nan timestamp", func(r *Result) { r.Events[0].Start = math.NaN() }},
		{"infinite score", func(r *Result) { r.Events[0].ScorePeak = math.Inf(1) }},
		{"outside coverage", func(r *Result) { r.Events[0].End = 31 }},
		{"unsupported label", func(r *Result) { r.Events[0].Kind = "unknown" }},
		{"mean above peak", func(r *Result) { r.Events[0].ScoreMean = .95 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := valid
			result.Events = append([]Event(nil), valid.Events...)
			tc.edit(&result)
			if err := Validate(result); err == nil {
				t.Fatal("malformed result accepted")
			}
		})
	}
}

func TestAnalyzeValidatesAndEchoesSourceFingerprint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio-events" {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"events":[],"model_digest":"d","source_fingerprint":"source","coverage":{"start_ts":0,"end_ts":1}}`))
	}))
	defer server.Close()
	client := &Client{URL: server.URL, HTTP: server.Client()}
	if _, err := client.Analyze(t.Context(), "audio.wav", ModelYAMNet, "source", ConfigVersion); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if _, err := client.Analyze(t.Context(), "audio.wav", ModelYAMNet, "stale", ConfigVersion); err == nil || !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatalf("expected fingerprint mismatch, got %v", err)
	}
}

func TestFingerprintFileTracksMetadataAndIgnoresRemoteSignatureQuery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "media.mp4")
	if err := os.WriteFile(path, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := FingerprintFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("other-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := FingerprintFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("changed size should change fingerprint")
	}
	same := filepath.Join(t.TempDir(), "same.mp4")
	if err := os.WriteFile(same, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := FingerprintFile(same)
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(3 * time.Hour)
	if err := os.Chtimes(same, later, later); err != nil {
		t.Fatal(err)
	}
	after, err := FingerprintFile(same)
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatal("mtime change should not change fingerprint")
	}
	one, err := FingerprintFile("https://media.example/video.mp4?id=A&exp=1&sig=old")
	if err != nil {
		t.Fatal(err)
	}
	two, err := FingerprintFile("https://media.example/video.mp4?sig=new&id=A&exp=2")
	if err != nil {
		t.Fatal(err)
	}
	if one != two {
		t.Fatal("rotating signed query changed stable remote fingerprint")
	}
	other, err := FingerprintFile("https://media.example/video.mp4?id=B&exp=3&sig=other")
	if err != nil {
		t.Fatal(err)
	}
	if one == other {
		t.Fatal("changed media identity query parameter did not change fingerprint")
	}
}

func TestEnsureReadyLoadsExistingModelWithoutInstalling(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"models":[{"name":"yamnet","ready":true,"fingerprint":"pinned-digest"}]}`))
		case "/v1/models/manage":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode management body: %v", err)
			}
			if body["action"] != "load" || body["model"] != ModelYAMNet {
				t.Errorf("unexpected management request: %#v", body)
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &Client{URL: server.URL, HTTP: server.Client()}
	digest, err := client.EnsureReady(t.Context(), ModelYAMNet)
	if err != nil {
		t.Fatalf("EnsureReady: %v", err)
	}
	if digest != "pinned-digest" {
		t.Fatalf("digest = %q", digest)
	}
	want := []string{"GET /v1/models", "POST /v1/models/manage", "GET /v1/models"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("requests = %#v, want %#v", calls, want)
	}
}

func TestCheckReadyRequiresConfiguredReadyRuntimeWithoutInstalling(t *testing.T) {
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"audio_events.model": ModelYAMNet})
	t.Setenv("AUDIO_EVENTS_URL", "")
	if err := CheckReady(ctx); err == nil || !strings.Contains(err.Error(), "AUDIO_EVENTS_URL is not configured") {
		t.Fatalf("missing runtime readiness error = %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			t.Errorf("unexpected readiness request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	defer server.Close()
	t.Setenv("AUDIO_EVENTS_URL", server.URL)
	if err := CheckReady(ctx); err == nil || !strings.Contains(err.Error(), "yamnet is not ready") {
		t.Fatalf("unready model error = %v", err)
	}
}

func TestEnsureReadyInstallsLoadsAndVerifiesMissingModel(t *testing.T) {
	var calls []string
	modelReady := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("missing bearer token: %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/models":
			if modelReady {
				_, _ = w.Write([]byte(`{"models":[{"name":"yamnet","ready":true,"fingerprint":"pinned-digest"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"models":[]}`))
			}
		case "/v1/models/manage":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode management body: %v", err)
			}
			if body["model"] != ModelYAMNet {
				t.Errorf("unexpected model: %#v", body)
			}
			switch body["action"] {
			case "install":
			case "load":
				modelReady = true
			default:
				t.Errorf("unexpected action: %#v", body)
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &Client{URL: server.URL, Token: "secret", HTTP: server.Client()}
	digest, err := client.EnsureReady(t.Context(), ModelYAMNet)
	if err != nil {
		t.Fatalf("EnsureReady: %v", err)
	}
	if digest != "pinned-digest" {
		t.Fatalf("digest = %q", digest)
	}
	want := []string{"GET /v1/models", "POST /v1/models/manage", "POST /v1/models/manage", "GET /v1/models"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("requests = %#v, want %#v", calls, want)
	}
}

func TestEnsureReadyReturnsErrorsWithoutClaimingReadiness(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "install fails",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					_, _ = w.Write([]byte(`{"models":[]}`))
					return
				}
				http.Error(w, "install failed", http.StatusInternalServerError)
			},
		},
		{
			name: "load fails",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					_, _ = w.Write([]byte(`{"models":[]}`))
					return
				}
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["action"] == "install" {
					_, _ = w.Write([]byte(`{}`))
					return
				}
				http.Error(w, "load failed", http.StatusInternalServerError)
			},
		},
		{
			name: "verification remains unready",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					_, _ = w.Write([]byte(`{"models":[]}`))
					return
				}
				_, _ = w.Write([]byte(`{}`))
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(tc.handler)
			defer server.Close()
			client := &Client{URL: server.URL, HTTP: server.Client()}
			digest, err := client.EnsureReady(t.Context(), ModelYAMNet)
			if err == nil || digest != "" {
				t.Fatalf("EnsureReady = (%q, %v), want error and empty digest", digest, err)
			}
		})
	}
}

func TestValidateAcousticSpeechAndMusic(t *testing.T) {
	for _, kind := range []string{"speech", "music"} {
		if err := Validate(Result{Fingerprint: "d", Coverage: Coverage{End: 30}, Events: []Event{{Kind: kind, Start: 1, End: 20, ScorePeak: .9, ScoreMean: .8}}}); err != nil {
			t.Fatal(err)
		}
	}
}
