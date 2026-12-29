package upload_api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
)

const (
	tusUser  = "11111111-1111-4111-8111-111111111111"
	tusOther = "22222222-2222-4222-8222-222222222222"
)

func withSpool(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	prev := spoolRoot
	spoolRoot = dir
	t.Cleanup(func() { spoolRoot = prev })
	return dir
}

func tusServer(t *testing.T) (*echo.Echo, *auth.SessionManager) {
	t.Helper()
	e := echo.New()
	sm := auth.NewSessionManager("tus-upload-test-secret")
	MountTus(e, sm, nil)
	return e, sm
}

func asUser(t *testing.T, sm *auth.SessionManager, user string, req *http.Request) {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := sm.SaveSession(rec, req, user, "tester", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	for _, ck := range rec.Result().Cookies() {
		req.AddCookie(ck)
	}
}

func do(e *echo.Echo, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func startUpload(t *testing.T, e *echo.Echo, sm *auth.SessionManager, filename string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"filename": filename})
	req := httptest.NewRequest(http.MethodPost, "/api/uploads", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	asUser(t, sm, tusUser, req)
	rec := do(e, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start %d %s", rec.Code, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["videoId"] == "" || resp["uploadUrl"] == "" {
		t.Fatalf("start response %#v", resp)
	}
	return resp["videoId"]
}

func createTus(t *testing.T, e *echo.Echo, sm *auth.SessionManager, id string, length int64) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/tus/"+id, nil)
	req.Header.Set("Tus-Resumable", tusVersion)
	req.Header.Set("Upload-Length", strconv.FormatInt(length, 10))
	asUser(t, sm, tusUser, req)
	return do(e, req)
}

func patchTus(t *testing.T, e *echo.Echo, sm *auth.SessionManager, user, id string, offset int64, payload string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/tus/"+id, strings.NewReader(payload))
	req.Header.Set("Tus-Resumable", tusVersion)
	req.Header.Set("Upload-Offset", strconv.FormatInt(offset, 10))
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	asUser(t, sm, user, req)
	return do(e, req)
}

func TestTusResumeConflictAndTornTail(t *testing.T) {
	dir := withSpool(t)
	e, sm := tusServer(t)
	name := "Redbar Radio S21E17 - 2024-02-29 - Red Bar Radio S21 E17.video.mp4"
	id := startUpload(t, e, sm, name)

	created := createTus(t, e, sm, id, 8)
	if created.Code != http.StatusCreated {
		t.Fatalf("create %d %s", created.Code, created.Body.String())
	}
	if created.Header().Get("Upload-Offset") != "0" || created.Header().Get("Location") != "/api/tus/"+id {
		t.Fatalf("create headers %#v", created.Header())
	}

	first := patchTus(t, e, sm, tusUser, id, 0, "aaaa")
	if first.Code != http.StatusNoContent || first.Header().Get("Upload-Offset") != "4" {
		t.Fatalf("patch %d offset %s", first.Code, first.Header().Get("Upload-Offset"))
	}

	again := createTus(t, e, sm, id, 8)
	if again.Code != http.StatusOK || again.Header().Get("Upload-Offset") != "4" {
		t.Fatalf("recreate %d offset %s body %s", again.Code, again.Header().Get("Upload-Offset"), again.Body.String())
	}

	conflict := patchTus(t, e, sm, tusUser, id, 0, "zzzz")
	if conflict.Code != http.StatusConflict || conflict.Header().Get("Upload-Offset") != "4" {
		t.Fatalf("conflict %d offset %s", conflict.Code, conflict.Header().Get("Upload-Offset"))
	}

	part := filepath.Join(dir, id, id+".part")
	f, err := os.OpenFile(part, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("ZZZZ"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	second := patchTus(t, e, sm, tusUser, id, 4, "bbbb")
	if second.Code != http.StatusNoContent || second.Header().Get("Upload-Offset") != "8" {
		t.Fatalf("resume %d offset %s body %s", second.Code, second.Header().Get("Upload-Offset"), second.Body.String())
	}
	got, err := os.ReadFile(part)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "aaaabbbb" {
		t.Fatalf("part %q", got)
	}

	head := httptest.NewRequest(http.MethodHead, "/api/tus/"+id, nil)
	head.Header.Set("Tus-Resumable", tusVersion)
	asUser(t, sm, tusUser, head)
	headed := do(e, head)
	if headed.Code != http.StatusOK || headed.Header().Get("Upload-Offset") != "8" {
		t.Fatalf("head %d offset %s", headed.Code, headed.Header().Get("Upload-Offset"))
	}

	other := httptest.NewRequest(http.MethodHead, "/api/tus/"+id, nil)
	other.Header.Set("Tus-Resumable", tusVersion)
	asUser(t, sm, tusOther, other)
	if code := do(e, other).Code; code != http.StatusNotFound {
		t.Fatalf("other owner %d", code)
	}

	ready, err := finishTusFiles(tusUser, id, name)
	if err != nil {
		t.Fatal(err)
	}
	if ready.Size != 8 || ready.Title != "Redbar Radio S21E17 - 2024-02-29 - Red Bar Radio S21 E17" {
		t.Fatalf("ready %#v", ready)
	}
	video, err := os.ReadFile(filepath.Join(dir, id, id+".mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if string(video) != "aaaabbbb" {
		t.Fatalf("video %q", video)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("part still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, id, "state.json")); !os.IsNotExist(err) {
		t.Fatalf("state still present: %v", err)
	}
	info, err := os.ReadFile(filepath.Join(dir, id, id+".info.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(info, []byte(`"extractor": "local_upload"`)) || !bytes.Contains(info, []byte(ready.Title)) {
		t.Fatalf("info %s", info)
	}
	if _, err := finishTusFiles(tusUser, id, name); err != nil {
		t.Fatal(err)
	}
	finished := httptest.NewRequest(http.MethodHead, "/api/tus/"+id, nil)
	finished.Header.Set("Tus-Resumable", tusVersion)
	asUser(t, sm, tusUser, finished)
	gotFinished := do(e, finished)
	if gotFinished.Code != http.StatusOK || gotFinished.Header().Get("Upload-Offset") != "8" {
		t.Fatalf("finished head %d offset %s body %s", gotFinished.Code, gotFinished.Header().Get("Upload-Offset"), gotFinished.Body.String())
	}
}

func TestTusDeclaresLengthAboveLegacyLimit(t *testing.T) {
	dir := withSpool(t)
	e, sm := tusServer(t)
	id := startUpload(t, e, sm, "episode.mp4")
	length := int64(20 << 30)
	created := createTus(t, e, sm, id, length)
	if created.Code != http.StatusCreated {
		t.Fatalf("create %d %s", created.Code, created.Body.String())
	}
	patched := patchTus(t, e, sm, tusUser, id, 0, "abcd")
	if patched.Code != http.StatusNoContent || patched.Header().Get("Upload-Offset") != "4" {
		t.Fatalf("patch %d %s", patched.Code, patched.Header().Get("Upload-Offset"))
	}
	info, err := os.Stat(filepath.Join(dir, id, id+".part"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 4 {
		t.Fatalf("size %d", info.Size())
	}
	req := httptest.NewRequest(http.MethodPost, "/api/uploads/"+id+"/complete", strings.NewReader(`{"filename":"episode.mp4"}`))
	req.Header.Set("Content-Type", "application/json")
	asUser(t, sm, tusUser, req)
	rec := do(e, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "incomplete") {
		t.Fatalf("complete %d %s", rec.Code, rec.Body.String())
	}
}

func TestTusRejectsTypeAndHugeLength(t *testing.T) {
	withSpool(t)
	e, sm := tusServer(t)
	body := bytes.NewReader([]byte(`{"filename":"notes.exe"}`))
	req := httptest.NewRequest(http.MethodPost, "/api/uploads", body)
	req.Header.Set("Content-Type", "application/json")
	asUser(t, sm, tusUser, req)
	if rec := do(e, req); rec.Code != http.StatusBadRequest {
		t.Fatalf("ext %d %s", rec.Code, rec.Body.String())
	}
	id := startUpload(t, e, sm, "episode.mkv")
	huge := createTus(t, e, sm, id, maxTusUploadBytes+1)
	if huge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("huge %d %s", huge.Code, huge.Body.String())
	}
	if _, err := io.ReadAll(huge.Body); err != nil {
		t.Fatal(err)
	}
}
