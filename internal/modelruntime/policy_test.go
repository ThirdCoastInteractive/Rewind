package modelruntime

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
	"time"
)

func TestBackgroundSchedule(t *testing.T) {
	p := DecodePreferences(nil)
	require.NoError(t, p.Apply([]byte(`{"schedule":"overnight","overnight_start":23,"overnight_end":4,"timezone":"America/Chicago","priority":"streaming"}`)))
	s := &db.ModelWorkspaceStateRow{}
	now := time.Date(2026, 12, 9, 5, 0, 0, 0, time.UTC)
	require.Empty(t, WaitingReason(now, s, p))
	require.NotEmpty(t, WaitingReason(now.Add(5*time.Hour), s, p))
	s.Recording = true
	require.Contains(t, WaitingReason(now, s, p), "recording")
	p.Schedule = "manual"
	require.Contains(t, WaitingReason(now, s, p), "paused")
	p.Schedule = "idle"
	s.Recording = false
	s.Editing = true
	require.Contains(t, WaitingReason(now, s, p), "editing")
	for _, bad := range []string{`{"timezone":"nowhere/town"}`, `{"context":4095}`, `{"tasks":["publish"]}`, `{"priority":"oops"}`, `{"cache_type":"f4"}`, `{"bogus":10}`, `{"num_gpu":-2}`, `{"overnight_start":24}`} {
		p = DecodePreferences(nil)
		require.Error(t, p.Apply([]byte(bad)), bad)
	}
}
func TestHardwareIdentityIgnoresTemporaryUsage(t *testing.T) {
	h := Hardware{CPUs: 4, RAM: 8 << 30, GPUs: []Device{{Name: "T", Total: 24 << 30}}}
	id := HardwareFingerprint(h)
	h.Observed = time.Now()
	h.DiskFree = 23
	h.Available = 42
	h.GPUs[0].Free = 12
	require.Equal(t, id, HardwareFingerprint(h))
	h.Backends = map[string]string{"llama.cpp": "test"}
	require.NotEqual(t, id, HardwareFingerprint(h))
}
func TestExternalProviderUsesPrivateConfiguration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "rejected", 401)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()
	key := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(key, []byte("fixture\n"), 0600))
	t.Setenv("REWIND_OPENAI_MODEL", "example")
	t.Setenv("REWIND_OPENAI_KEY_FILE", key)
	t.Setenv("REWIND_OPENAI_BASE_URL", "http://remote.example")
	require.Nil(t, externalModel())
	t.Setenv("REWIND_OPENAI_BASE_URL", srv.URL+"/v1")
	model := externalModel()
	require.NotNil(t, model)
	encoded, _ := json.Marshal(model)
	for _, secret := range []string{"fixture", srv.URL, key} {
		require.NotContains(t, string(encoded), secret)
	}
	in := ChatRequest{Model: model.Name, ExpectedDigest: model.Digest, Messages: []Message{{Role: "user", Content: "test"}}}
	call := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		serveExternal(w, httptest.NewRequest("POST", "/", strings.NewReader("")), in)
		return w
	}
	w := call()
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "hello")
	require.NotContains(t, w.Body.String(), "fixture")
	in.ExpectedDigest = "stale"
	require.Equal(t, 409, call().Code)
}
