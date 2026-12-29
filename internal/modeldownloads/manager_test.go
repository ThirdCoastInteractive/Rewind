package modeldownloads

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func example(b byte) []byte  { return append([]byte("GGUF"), bytes.Repeat([]byte{b}, 128<<10)...) }
func sum(data []byte) string { d := sha256.Sum256(data); return hex.EncodeToString(d[:]) }

func localStore(t *testing.T) *manager {
	t.Helper()
	t.Setenv("REWIND_HF_TOKEN", "")
	t.Setenv("REWIND_HF_TOKEN_FILE", "")
	m, e := openManager(t.TempDir())
	require.NoError(t, e)
	return m
}
func action(t *testing.T, m *manager, in Request) Response {
	t.Helper()
	b, e := json.Marshal(in)
	require.NoError(t, e)
	req := httptest.NewRequest(http.MethodPost, "/v1/downloads", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var r Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &r))
	return r
}
func launch(m *manager) func() {
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); m.work(ctx) }()
	return func() { cancel(); <-ended }
}
func waitFor(t *testing.T, m *manager, id, status string) Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, e := m.apply(t.Context(), Request{Action: "list", ID: id})
		require.NoError(t, e)
		j := out.Download
		require.NotNil(t, j)
		if j.Status == status {
			return *j
		}
		if j.Status == "failed" || time.Now().After(deadline) {
			t.Fatalf("Expected %s, got %+v", status, *j)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRemoteInstallResumeAndRecovery(t *testing.T) {
	m := localStore(t)
	t.Setenv("REWIND_HF_TOKEN", "test-only-secret")
	rev := strings.Repeat("a", 40)
	files := map[string][]byte{
		"UD-IQ4_XS/Example-UD-IQ4_XS-00001-of-00002.gguf": example(1),
		"UD-IQ4_XS/Example-UD-IQ4_XS-00002-of-00002.gguf": example(2),
		"mmproj-BF16.gguf":          example(3),
		"MTP/DFlash-UD-IQ4_XS.gguf": example(4),
	}
	var requests, resumed atomic.Int32
	started := make(chan struct{})
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-only-secret" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.URL.Path == "/api/models/team/model/revision/main" && r.URL.Query().Get("blobs") == "true" {
			var siblings []map[string]any
			for path, data := range files {
				siblings = append(siblings, map[string]any{"rfilename": path, "lfs": map[string]any{"sha256": sum(data), "size": len(data)}})
			}
			json.NewEncoder(w).Encode(map[string]any{"sha": rev, "gated": "manual", "cardData": map[string]any{"license": "apache-2.0"}, "siblings": siblings})
			return
		}
		data, ok := files[strings.TrimPrefix(r.URL.Path, "/team/model/resolve/"+rev+"/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		count := requests.Add(1)
		if count == 1 {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data[:65536])
			w.(http.Flusher).Flush()
			close(started)
			<-r.Context().Done()
			return
		}
		if r.Header.Get("Range") != "" {
			resumed.Add(1)
		}
		http.ServeContent(w, r, "model.gguf", time.Time{}, bytes.NewReader(data))
	}))
	defer h.Close()
	m.hub = h.URL
	req := Request{Action: "plan", Model: "gguf:test", Repo: "team/model", Quant: "UD-IQ4_XS", Engram: true, Projector: "mmproj-BF16.gguf"}
	p := action(t, m, req).Plan
	require.Len(t, p.Files, 3)
	require.True(t, p.Gated)
	require.Equal(t, "apache-2.0", p.License)
	require.True(t, p.Fits)
	require.Equal(t, rev, p.Revision)
	req.OperationKey = "install"
	req.Action = "install"
	_, e := m.apply(t.Context(), req)
	require.ErrorContains(t, e, "license")
	req.AcceptLicense = true
	id := action(t, m, req).Download.ID
	require.Equal(t, id, action(t, m, req).Download.ID)
	stop := launch(m)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		stop()
		t.Fatal("download not started")
	}
	require.Eventually(t, func() bool { return regularSize(m.partial(p.Files[0].Hash), 65536) }, 2*time.Second, 10*time.Millisecond)
	paused := action(t, m, Request{Action: "pause", ID: id, OperationKey: "pause"})
	require.Equal(t, "paused", paused.Download.Status)
	require.EqualValues(t, 65536, paused.Download.CompletedBytes)
	stop()
	journal, e := os.ReadFile(m.journalPath())
	require.NoError(t, e)
	require.NotContains(t, string(journal), "test-only-secret")
	m, e = openManager(m.dir)
	require.NoError(t, e)
	m.hub = h.URL
	require.Equal(t, id, action(t, m, req).Download.ID)
	stop = launch(m)
	defer stop()
	action(t, m, Request{Action: "resume", ID: id, OperationKey: "resume"})
	j := waitFor(t, m, id, "complete")
	require.Equal(t, p.TotalBytes, j.CompletedBytes)
	require.Equal(t, int32(1), resumed.Load())
	installed := m.installed()
	require.Len(t, installed, 1)
	require.True(t, installed[0].Vision)
	require.True(t, installed[0].Engram)
	require.FileExists(t, installed[0].ModelPath)
	require.FileExists(t, installed[0].ProjectorPath)
	require.Contains(t, installed[0].ModelPath, "00001-of-00002")
	before := requests.Load()
	// Reopen the durable manifest as the runtime would after restart.
	reopened, e := openManager(m.dir)
	require.NoError(t, e)
	require.Equal(t, installed, reopened.installed())
	current.Lock()
	previousStore := current.store
	current.store = reopened
	current.Unlock()
	defer func() {
		current.Lock()
		current.store = previousStore
		current.Unlock()
	}()
	loaded, e := Lookup(req.Model)
	require.NoError(t, e)
	require.Equal(t, installed[0], loaded)
	two := strings.Replace(installed[0].ModelPath, "00001-of-00002", "00002-of-00002", 1)
	require.NoError(t, os.Remove(two))
	require.True(t, m.installed()[0].NeedsRepair)
	_, e = Lookup(req.Model)
	require.ErrorContains(t, e, "Repair")
	restored := action(t, m, Request{Action: "repair", Model: req.Model, OperationKey: "restore-shard"})
	waitFor(t, m, restored.Download.ID, "complete")
	require.FileExists(t, two)
	require.False(t, m.installed()[0].NeedsRepair)
	_, e = Lookup(req.Model)
	require.NoError(t, e)
	require.Equal(t, before, requests.Load())
	req.Model = "gguf:another"
	_, e = m.apply(t.Context(), req)
	require.ErrorContains(t, e, "already used")
	req.OperationKey = "second"
	waitFor(t, m, action(t, m, req).Download.ID, "complete")
	require.Equal(t, before, requests.Load())
	// The corrupt shared blob must be downloaded and the release link replaced.
	require.NoError(t, os.WriteFile(m.blob(p.Files[0].Hash), example(42), 0600))
	fix := action(t, m, Request{Action: "repair", Model: req.Model, OperationKey: "repair"})
	waitFor(t, m, fix.Download.ID, "complete")
	require.Equal(t, before+1, requests.Load())
	require.NoError(t, verify(t.Context(), installed[0].ModelPath, p.Files[0]))
	var checks int
	old := BeforeMutation
	defer func() { BeforeMutation = old }()
	BeforeMutation = func(string) (func(), error) { checks++; _ = m.installed(); return func() {}, nil }
	remove := Request{Action: "remove", Model: req.Model, OperationKey: "remove"}
	action(t, m, remove)
	action(t, m, remove)
	require.Equal(t, 1, checks)
	require.Len(t, m.installed(), 1)
	require.FileExists(t, installed[0].ModelPath)
	action(t, m, Request{Action: "remove", Model: "gguf:test", OperationKey: "last"})
	require.Eventually(t, func() bool { _, err := os.Stat(installed[0].ModelPath); return os.IsNotExist(err) }, time.Second, time.Millisecond)
}

func TestImportScheduleRollbackCancel(t *testing.T) {
	m := localStore(t)
	importReq := Request{Action: "import", Model: "gguf:test", AcceptLicense: true, Import: "demo.gguf", OperationKey: "import"}
	local := filepath.Join(m.dir, "import", importReq.Import)
	require.NoError(t, os.WriteFile(local, example(1), 0600))
	preview := action(t, m, Request{Action: "plan", Model: importReq.Model, Import: importReq.Import})
	require.EqualValues(t, len(example(1)), preview.Plan.RequiredBytes)
	require.Empty(t, preview.Plan.Revision)
	require.Empty(t, preview.Plan.Files[0].Hash)
	id := action(t, m, importReq).Download.ID
	stop := launch(m)
	defer stop()
	original := waitFor(t, m, id, "complete")
	first := m.installed()[0]
	require.Equal(t, original.Revision, first.Digest)
	require.NoError(t, os.WriteFile(local, example(2), 0600))
	importReq.OperationKey = "new"
	id = action(t, m, importReq).Download.ID
	waitFor(t, m, id, "complete")
	require.NotEqual(t, first.Digest, m.installed()[0].Digest)
	rollback := action(t, m, Request{Action: "rollback", Model: "gguf:test", Revision: original.Revision, OperationKey: "rollback"})
	require.Len(t, rollback.History, 1)
	waitFor(t, m, rollback.Download.ID, "complete")
	require.Equal(t, first.Digest, m.installed()[0].Digest)
	data, e := os.ReadFile(first.ModelPath)
	require.NoError(t, e)
	require.Equal(t, example(1), data)
	importReq.OperationKey = "delayed"
	require.NoError(t, os.WriteFile(local, example(3), 0600))
	importReq.StartAt = time.Now().Add(time.Hour)
	id = action(t, m, importReq).Download.ID
	action(t, m, Request{Action: "prioritize", ID: id, Priority: 99, Bandwidth: 200, OperationKey: "move"})
	downloading := waitFor(t, m, id, "downloading")
	require.Equal(t, int64(200), downloading.Bandwidth)
	action(t, m, Request{Action: "cancel", ID: id, OperationKey: "cancel"})
	waitFor(t, m, id, "cancelled")
	require.FileExists(t, local)
	require.Equal(t, first.Digest, m.installed()[0].Digest)
}

func TestTransientAndPermanentFailures(t *testing.T) {
	m := localStore(t)
	var calls atomic.Int32
	rev := strings.Repeat("c", 40)
	data := example(33)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			http.Error(w, "gateway error", 503)
		case 2:
			fmt.Fprintf(w, `{"sha":%q,"siblings":[{"rfilename":"example-Q4.gguf","lfs":{"sha256":%q,"size":%d}}]}`, rev, sum(data), len(data))
		case 3:
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data[:700])
		case 4:
			if r.Header.Get("Range") != "bytes=700-" {
				t.Error("expected range request after a short read")
			}
			http.ServeContent(w, r, "model.gguf", time.Time{}, bytes.NewReader(data))
		default:
			http.Error(w, "never expose this response", 403)
		}
	}))
	defer h.Close()
	m.hub = h.URL
	stop := launch(m)
	defer stop()
	req := Request{Action: "install", Model: "gguf:retry", Repo: "org/model", Quant: "Q4", AcceptLicense: true, OperationKey: "attempt"}
	ok := waitFor(t, m, action(t, m, req).Download.ID, "complete")
	require.Equal(t, 2, ok.Attempt)
	require.Empty(t, ok.Error)
	req.OperationKey = "denied"
	denied := waitFor(t, m, action(t, m, req).Download.ID, "failed")
	require.Contains(t, denied.Error, "access denied")
	require.NotContains(t, denied.Error, "never expose")
	require.Equal(t, int32(5), calls.Load())
	require.Len(t, m.installed(), 1)
}

func TestBadShardAndPath(t *testing.T) {
	bad := []string{"..", "../file.gguf", "/absolute", "https://files", "a\\b", "a/../b", "a?access_token", "a%2f..", "a#tag"}
	for _, s := range bad {
		require.False(t, validPath(s), s)
	}
	p := Request{Quant: "UD-IQ4_XS"}
	_, e := selectFiles([]File{{Name: "model-UD-IQ4_XS-00001-of-00002.gguf"}}, p)
	require.ErrorContains(t, e, "shard")
	_, e = selectFiles([]File{{Name: "model-UD-IQ4_XS.gguf", Size: 1024}}, p)
	require.ErrorContains(t, e, "SHA-256")
	client := newClient()
	req := &http.Request{URL: &url.URL{Scheme: "https", Host: "attacker.invalid"}, Header: http.Header{"Authorization": {"Bearer private"}}}
	require.Error(t, client.CheckRedirect(req, nil))
	require.Empty(t, req.Header.Get("Authorization"))
}

func TestUnfinishedJournalRecovery(t *testing.T) {
	m := localStore(t)
	r := Request{Action: "import", OperationKey: "add", Import: "local.gguf", Model: "gguf:recover", AcceptLicense: true}
	require.NoError(t, os.WriteFile(filepath.Join(m.dir, "import", "local.gguf"), example(3), 0600))
	id := action(t, m, r).Download.ID
	j, ctx := m.claim(t.Context())
	require.NotNil(t, j)
	defer m.stop()
	j.Status = "downloading"
	require.NoError(t, m.update(ctx, j, true))
	restored, e := openManager(m.dir)
	require.NoError(t, e)
	stop := launch(restored)
	defer stop()
	waitFor(t, restored, id, "complete")
	require.Len(t, restored.installed(), 1)
}
