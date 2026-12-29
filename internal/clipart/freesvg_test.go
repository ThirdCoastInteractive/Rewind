package clipart

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/encryption"
)

const redSquareSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10" viewBox="0 0 10 10"><rect width="10" height="10" fill="#0000ff"/></svg>`

func TestParseDrawingsAcceptsUndocumentedShapes(t *testing.T) {
	cases := []struct {
		name string
		body string
		id   string
	}{
		{"data", `{"data":[{"id":75119,"title":"Roses","tags":["rose","bud"],"preview":"https://freesvg.org/p.png"}]}`, "75119"},
		{"svgs", `{"svgs":[{"svg_id":"12","name":"Sandwich"}]}`, "12"},
		{"array", `[{"id":"3","description":"Engraving","img":"https://example.com/a.png"}]`, "3"},
		{"nested", `{"data":{"results":[{"svgId":"44","title":"Leaf"}]}}`, "44"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDrawings([]byte(tc.body), "https://freesvg.org")
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].ID != tc.id {
				t.Fatalf("drawings=%+v", got)
			}
			if got[0].DownloadURL != "https://freesvg.org/download/"+tc.id {
				t.Fatalf("download=%s", got[0].DownloadURL)
			}
		})
	}
	if _, err := ParseDrawings([]byte(`{"message":"nope"}`), "https://freesvg.org"); err == nil {
		t.Fatal("unexpected object was treated as an empty list")
	}
	empty, err := ParseDrawings([]byte(`{"results":[]}`), "https://freesvg.org")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty=%v %v", empty, err)
	}
}

func TestTokenExpiryReadsUnverifiedPayload(t *testing.T) {
	future := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	exp, ok := tokenExpiry(jwtClaims(t, map[string]any{"exp": future.Unix()}))
	if !ok || exp == nil || !exp.Equal(future) {
		t.Fatalf("exp=%v ok=%v", exp, ok)
	}
	if _, ok = tokenExpiry(jwtClaims(t, map[string]any{"sub": "ada"})); ok {
		t.Fatal("missing exp was accepted")
	}
	if err := tokenStillValid(nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	if err := tokenStillValid(&past, time.Now()); err != ErrExpired {
		t.Fatalf("past=%v", err)
	}
	ahead := time.Now().Add(time.Hour)
	if err := tokenStillValid(&ahead, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizePage(0); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizePage(101); err == nil {
		t.Fatal("page 101 accepted")
	}
}

func TestSignInRedactsPassword(t *testing.T) {
	const password = "clipart-sign-in-secret"
	var sawAuth, sawAgent string
	var sent []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawAgent = r.Header.Get("User-Agent")
		sent, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "rejected "+password)
	}))
	t.Cleanup(srv.Close)
	store := NewStore(nil, t.TempDir(), nil)
	store.apiBase = srv.URL
	store.client = srv.Client()
	_, err := store.login(context.Background(), "ada@example.com", password)
	if err == nil || strings.Contains(err.Error(), password) {
		t.Fatalf("error leaked or was empty: %v", err == nil)
	}
	if sawAuth != "" || sawAgent != "Rewind" || !bytes.Contains(sent, []byte(password)) {
		t.Fatalf("login request auth=%q agent=%q sent=%v", sawAuth, sawAgent, bytes.Contains(sent, []byte(password)))
	}
}

func TestSignInReadsExpiry(t *testing.T) {
	exp := time.Date(2031, 6, 1, 0, 0, 0, 0, time.UTC)
	token := jwtClaims(t, map[string]any{"exp": exp.Unix()})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/auth/login" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "ok", "token": token})
	}))
	t.Cleanup(srv.Close)
	store := NewStore(nil, t.TempDir(), nil)
	store.apiBase = srv.URL
	store.client = srv.Client()
	got, err := store.login(context.Background(), "ada@example.com", "not-stored")
	if err != nil {
		t.Fatal(err)
	}
	if got.missing || got.expires == nil || !got.expires.Equal(exp) || got.token != token {
		t.Fatalf("missing=%v exp=%v", got.missing, got.expires)
	}
	plain := jwtClaims(t, map[string]any{"sub": "ada"})
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": plain})
	}))
	t.Cleanup(srv2.Close)
	store.apiBase = srv2.URL
	store.client = srv2.Client()
	got, err = store.login(context.Background(), "ada@example.com", "not-stored")
	if err != nil || !got.missing || got.expires != nil {
		t.Fatalf("missing expiry: %+v %v", got, err)
	}
}

func TestDownloadOmitsAuthorization(t *testing.T) {
	var got string
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		got = r.Header.Get("Authorization")
		if r.URL.Path != "/download/75119" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("User-Agent") != "Rewind" {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = io.WriteString(w, redSquareSVG)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	store := NewStore(nil, dir, nil)
	store.apiBase = srv.URL
	store.client = srv.Client()
	body, err := store.ReadSVG(context.Background(), "freesvg", "75119")
	if err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatalf("download sent Authorization %q", got)
	}
	if !bytes.Contains(body, []byte("<svg")) {
		t.Fatalf("body %q", body)
	}
	cached := filepath.Join(dir, "clipart", "freesvg", "75119.svg")
	if _, err = os.Stat(cached); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ReadSVG(context.Background(), "freesvg", "75119"); err != nil {
		t.Fatal(err)
	}
	if hits != 1 {
		t.Fatalf("cache miss hits=%d", hits)
	}
	if _, err = store.ReadSVG(context.Background(), "freesvg", "../75119"); err == nil {
		t.Fatal("path escape accepted")
	}
}

func TestDoStripsBearerOnDownloadPath(t *testing.T) {
	var searchAuth, downloadAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/download/"):
			downloadAuth = r.Header.Get("Authorization")
		default:
			searchAuth = r.Header.Get("Authorization")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	store := NewStore(nil, t.TempDir(), nil)
	store.client = srv.Client()
	if _, _, err := store.do(context.Background(), http.MethodGet, srv.URL+"/api/v1/search", "test-token", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.do(context.Background(), http.MethodGet, srv.URL+"/download/75119", "test-token", nil); err != nil {
		t.Fatal(err)
	}
	if searchAuth != "Bearer test-token" || downloadAuth != "" {
		t.Fatalf("search=%q download=%q", searchAuth, downloadAuth)
	}
}

func TestSealTokenIsNotPlaintext(t *testing.T) {
	mgr, err := encryption.NewManagerWithChaCha20Poly1305(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(nil, t.TempDir(), mgr)
	const token = "header.payload.sig"
	field, err := store.seal(token)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := field.Value()
	if err != nil {
		t.Fatal(err)
	}
	buf, ok := raw.([]byte)
	if !ok || bytes.Contains(buf, []byte(token)) {
		t.Fatal("sealed value was plaintext or the wrong type")
	}
	plain, err := encryption.DecryptValue(mgr, &field)
	if err != nil || plain != token {
		t.Fatal("seal roundtrip failed")
	}
}

func jwtClaims(t *testing.T, claims map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + base64.RawURLEncoding.EncodeToString(payload) + ".x"
}
