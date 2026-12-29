package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestProbeAudioEventsRuntimeRequiresConfiguredReadySidecar(t *testing.T) {
	for _, tc := range []struct {
		name      string
		model     string
		response  string
		wantReady bool
	}{
		{name: "enabled ready model", model: "yamnet", response: `{"models":[{"name":"yamnet","ready":true,"fingerprint":"pinned-digest"}]}`, wantReady: true},
		{name: "enabled but not ready", model: "yamnet", response: `{"models":[{"name":"yamnet","ready":false,"fingerprint":""}]}`},
		{name: "disabled setting", model: "off", response: `{"models":[{"name":"yamnet","ready":true,"fingerprint":"pinned-digest"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
					t.Errorf("unexpected probe request: %s %s", r.Method, r.URL.Path)
				}
				if r.Header.Get("Authorization") != "Bearer probe-token" {
					t.Errorf("authorization header = %q", r.Header.Get("Authorization"))
				}
				_, _ = w.Write([]byte(tc.response))
			}))
			defer server.Close()
			t.Setenv("AUDIO_EVENTS_URL", server.URL)
			t.Setenv("AUDIO_EVENTS_TOKEN", "probe-token")
			ctx := runtimecfg.WithSnapshot(t.Context(), runtimecfg.Snapshot{"audio_events.model": tc.model})
			err := probeAudioEventsRuntime(ctx)
			if got := audioEventsRuntimeReady.Load(); got != tc.wantReady {
				t.Fatalf("runtime ready = %v, want %v (probe error: %v)", got, tc.wantReady, err)
			}
			if tc.wantReady && err != nil {
				t.Fatalf("ready sidecar rejected: %v", err)
			}
			if !tc.wantReady && err == nil {
				t.Fatal("unready or disabled sidecar was accepted")
			}
		})
	}
}
