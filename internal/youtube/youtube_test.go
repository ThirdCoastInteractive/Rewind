package youtube

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestNormalizePrivacy(t *testing.T) {
	now := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	status, at, err := NormalizePrivacy("", "", now)
	if err != nil || status != "private" || at != "" {
		t.Fatalf("default %s %s %v", status, at, err)
	}
	status, at, err = NormalizePrivacy("scheduled", "2026-10-14T00:00:00Z", now)
	if err != nil || status != "private" || at != "2026-10-14T00:00:00Z" {
		t.Fatalf("scheduled %s %s %v", status, at, err)
	}
	status, at, err = NormalizePrivacy("public", "", now)
	if err != nil || status != "public" || at != "" {
		t.Fatalf("public %s %s %v", status, at, err)
	}
	if _, _, err = NormalizePrivacy("scheduled", "", now); err == nil {
		t.Fatal("scheduled without publish_at should fail")
	}
}

func TestAuthURLAsksForRefresh(t *testing.T) {
	raw := AuthURL("client", "https://example.com/cb", "state")
	if !strings.Contains(raw, "access_type=offline") || !strings.Contains(raw, "prompt=consent") || !strings.Contains(raw, "youtube.upload") || !strings.Contains(raw, "youtube.force-ssl") || !strings.Contains(raw, "yt-analytics.readonly") {
		t.Fatal(raw)
	}
	if _, err := ParseState("secret", SignState("secret", "account-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseState("secret", "account-1.nope"); err == nil {
		t.Fatal("expected a bad state to fail")
	}
}

func TestUploadResumable(t *testing.T) {
	var sawRefresh, sawSession, sawPut bool
	var notifySubscribers string
	var privacy string
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		sawRefresh = true
		_ = r.ParseForm()
		if r.Form.Get("refresh_token") != "refresh" {
			t.Errorf("refresh token %q", r.Form.Get("refresh_token"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"access"}`)
	})
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		sawSession = true
		notifySubscribers = r.URL.Query().Get("notifySubscribers")
		body, _ := io.ReadAll(r.Body)
		privacy = string(body)
		if r.Header.Get("Authorization") != "Bearer access" {
			t.Errorf("auth %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Location", "http://"+r.Host+"/put")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/put", func(w http.ResponseWriter, r *http.Request) {
		sawPut = true
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"yt-1"}`)
	})
	mux.HandleFunc("/videos", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[{"id":"yt-1","processingDetails":{"processingStatus":"processing"}}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(path, []byte("video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := (Client{HTTP: srv.Client(), TokenURL: srv.URL + "/token", UploadURL: srv.URL + "/upload", APIBase: srv.URL}).Upload(t.Context(), Account{
		ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh",
	}, Request{FilePath: path, Title: "Night", Description: "d", Tags: []string{"show"}, Privacy: "public"})
	if err != nil {
		t.Fatal(err)
	}
	if got.VideoID != "yt-1" || got.ProcessingStatus != "processing" || !sawRefresh || !sawSession || !sawPut {
		t.Fatalf("result %+v refresh %v session %v put %v", got, sawRefresh, sawSession, sawPut)
	}
	if !strings.Contains(privacy, `"privacyStatus":"public"`) {
		t.Fatal(privacy)
	}
	if !strings.Contains(privacy, `"description":"d"`) || !strings.Contains(privacy, `"tags":["show"]`) {
		t.Fatalf("required metadata was not sent to YouTube: %s", privacy)
	}
	if notifySubscribers != "false" {
		t.Fatalf("default notifySubscribers query = %q, want false", notifySubscribers)
	}
}

func TestUploadNotifySubscribersOptIn(t *testing.T) {
	var notifySubscribers string
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"access"}`)
	})
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		notifySubscribers = r.URL.Query().Get("notifySubscribers")
		w.Header().Set("Location", "http://"+r.Host+"/put")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/put", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"yt-1"}`)
	})
	mux.HandleFunc("/videos", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[{"id":"yt-1","processingDetails":{"processingStatus":"processing"}}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(path, []byte("video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := (Client{HTTP: srv.Client(), TokenURL: srv.URL + "/token", UploadURL: srv.URL + "/upload", APIBase: srv.URL}).Upload(t.Context(), Account{
		ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh",
	}, Request{FilePath: path, Title: "Night", Description: "A show discussion", Tags: []string{"show"}, Privacy: "public", NotifySubscribers: true})
	if err != nil {
		t.Fatal(err)
	}
	if notifySubscribers != "true" {
		t.Fatalf("notifySubscribers query = %q, want true", notifySubscribers)
	}
}

func TestWithChapters(t *testing.T) {
	got, err := WithChapters("hello", []Chapter{{Title: "Start", StartSeconds: 0}, {Title: "Later", StartSeconds: 3661}})
	if err != nil || got != "hello\n\n0:00 Start\n1:01:01 Later" {
		t.Fatalf("%q %v", got, err)
	}
	plain, err := WithChapters("hello", nil)
	if err != nil || plain != "hello" {
		t.Fatalf("%q %v", plain, err)
	}
}

func TestUploadPlaylistAndThumbnail(t *testing.T) {
	var createdPlaylist, addedVideo, thumbType bool
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"access"}`)
	})
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://"+r.Host+"/put")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/put", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"yt-1"}`)
	})
	mux.HandleFunc("/videos", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[{"id":"yt-1","processingDetails":{"processingStatus":"processing"}}]}`)
	})
	mux.HandleFunc("/playlists", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"items":[{"id":"other","snippet":{"title":"Something Else"}}]}`)
			return
		}
		createdPlaylist = true
		_, _ = io.WriteString(w, `{"id":"pl-1"}`)
	})
	mux.HandleFunc("/playlistItems", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		addedVideo = strings.Contains(string(body), `"videoId":"yt-1"`) && strings.Contains(string(body), `"playlistId":"pl-1"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"item-1"}`)
	})
	mux.HandleFunc("/thumbnails/set", func(w http.ResponseWriter, r *http.Request) {
		thumbType = r.Header.Get("Content-Type") == "image/jpeg"
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "clip.mp4")
	thumb := filepath.Join(dir, "thumb.jpg")
	if err := os.WriteFile(path, []byte("video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(thumb, []byte("jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := (Client{HTTP: srv.Client(), TokenURL: srv.URL + "/token", UploadURL: srv.URL + "/upload", APIBase: srv.URL}).Upload(t.Context(), Account{
		ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh",
	}, Request{FilePath: path, Title: "Night", Description: "A show discussion", Tags: []string{"show"}, Privacy: "private", Playlist: "Nightly", Thumbnail: thumb})
	if err != nil {
		t.Fatal(err)
	}
	if got.VideoID != "yt-1" || got.Warning != "" || !createdPlaylist || !addedVideo || !thumbType {
		t.Fatalf("result %+v playlist %v item %v thumb %v", got, createdPlaylist, addedVideo, thumbType)
	}
}

func TestUploadMissingCredential(t *testing.T) {
	_, err := (Client{}).Upload(t.Context(), Account{}, Request{Title: "x", FilePath: "missing"})
	if err == nil || !strings.Contains(err.Error(), "youtube_not_configured") {
		t.Fatal(err)
	}
}

func TestPickAccount(t *testing.T) {
	channel := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	rows := []*db.ListActiveYouTubeCredentialsRow{
		{ClientID: "a", ClientSecret: "s", RefreshToken: "r", ChannelID: other},
		{ClientID: "b", ClientSecret: "s", RefreshToken: "r", ChannelID: channel},
	}
	got, err := PickAccount(rows, channel)
	if err != nil || got.ClientID != "b" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err = PickAccount(rows, pgtype.UUID{}); err == nil {
		t.Fatal("two channel accounts and no default should fail")
	}
	rows = append(rows, &db.ListActiveYouTubeCredentialsRow{ClientID: "c", ClientSecret: "s", RefreshToken: "r"})
	got, err = PickAccount(rows, pgtype.UUID{})
	if err != nil || got.ClientID != "c" {
		t.Fatalf("unscoped %+v %v", got, err)
	}
}

func TestOAuthExchangeUsesMockProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_id") != "client" || r.Form.Get("client_secret") != "secret" || r.Form.Get("code") != "code" || r.Form.Get("redirect_uri") != "https://rewind.example/admin/webhooks/youtube/callback" || r.Form.Get("grant_type") != "authorization_code" {
			t.Errorf("wrong token exchange form")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"refresh_token":"fixture-refresh"}`)
	}))
	defer server.Close()
	got, err := Exchange(t.Context(), server.Client(), "client", "secret", "code", "https://rewind.example/admin/webhooks/youtube/callback", server.URL)
	if err != nil || got != "fixture-refresh" {
		t.Fatalf("exchange %q %v", got, err)
	}
}
