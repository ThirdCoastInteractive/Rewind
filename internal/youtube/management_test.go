package youtube

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUpdateVideoVisibilityVerifiesOwnershipAndPreservesWritableStatus(t *testing.T) {
	var update map[string]json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer access" {
			t.Errorf("authorization header=%q", r.Header.Get("Authorization"))
		}
		switch {
		case r.URL.Path == "/youtube/v3/channels":
			if r.URL.Query().Get("mine") != "true" {
				t.Errorf("channel query=%v", r.URL.Query())
			}
			_, _ = io.WriteString(w, `{"items":[{"id":"UC-other"},{"id":"UC-owned"}]}`)
		case r.URL.Path == "/youtube/v3/videos" && r.Method == http.MethodGet:
			if r.URL.Query().Get("id") != "yt-video" {
				t.Errorf("video query=%v", r.URL.Query())
			}
			_, _ = io.WriteString(w, `{"items":[{"id":"yt-video","snippet":{"channelId":"UC-owned"},"status":{"privacyStatus":"private","publishAt":"2026-12-01T12:00:00Z","license":"creativeCommon","embeddable":true,"publicStatsViewable":false,"selfDeclaredMadeForKids":true,"containsSyntheticMedia":false,"uploadStatus":"processed","madeForKids":true}}]}`)
		case r.URL.Path == "/youtube/v3/videos" && r.Method == http.MethodPut:
			if r.URL.Query().Get("part") != "status" {
				t.Errorf("update query=%v", r.URL.Query())
			}
			if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
				t.Errorf("decode update: %v", err)
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	if err := client.UpdateVideoVisibility(context.Background(), testAccount(), "UC-owned", "yt-video", "unlisted", ""); err != nil {
		t.Fatal(err)
	}
	var status map[string]json.RawMessage
	if err := json.Unmarshal(update["status"], &status); err != nil {
		t.Fatal(err)
	}
	var privacy, license string
	var embeddable, stats, kids, synthetic bool
	_ = json.Unmarshal(status["privacyStatus"], &privacy)
	_ = json.Unmarshal(status["license"], &license)
	_ = json.Unmarshal(status["embeddable"], &embeddable)
	_ = json.Unmarshal(status["publicStatsViewable"], &stats)
	_ = json.Unmarshal(status["selfDeclaredMadeForKids"], &kids)
	_ = json.Unmarshal(status["containsSyntheticMedia"], &synthetic)
	if privacy != "unlisted" || license != "creativeCommon" || !embeddable || stats || !kids || synthetic {
		t.Fatalf("writable status not preserved: %s", update["status"])
	}
	if _, exists := status["publishAt"]; exists {
		t.Fatal("visibility change left scheduled publishAt in place")
	}
	if _, exists := status["uploadStatus"]; exists {
		t.Fatal("read-only uploadStatus was sent to videos.update")
	}
	if _, exists := status["madeForKids"]; exists {
		t.Fatal("read-only madeForKids was sent to videos.update")
	}
}

func TestUpdateVideoVisibilityRejectsNonOwnedVideoBeforeWrite(t *testing.T) {
	var updates int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		switch r.URL.Path {
		case "/youtube/v3/channels":
			_, _ = io.WriteString(w, `{"items":[{"id":"UC-owned"}]}`)
		case "/youtube/v3/videos":
			if r.Method == http.MethodPut {
				updates++
			}
			_, _ = io.WriteString(w, `{"items":[{"id":"yt-video","snippet":{"channelId":"UC-someone-else"},"status":{"privacyStatus":"private"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	err := client.UpdateVideoVisibility(context.Background(), testAccount(), "UC-owned", "yt-video", "public", "")
	if err == nil || !strings.Contains(err.Error(), "belongs to channel") || updates != 0 {
		t.Fatalf("foreign video error=%v updates=%d", err, updates)
	}
}

func TestUpdateVideoVisibilitySupportsFutureScheduleAndRequiresOwnedChannel(t *testing.T) {
	var status map[string]json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		switch r.URL.Path {
		case "/youtube/v3/channels":
			_, _ = io.WriteString(w, `{"items":[{"id":"UC-owned"}]}`)
		case "/youtube/v3/videos":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `{"items":[{"id":"yt-video","snippet":{"channelId":"UC-owned"},"status":{"privacyStatus":"public","license":"youtube"}}]}`)
				return
			}
			var body struct {
				Status map[string]json.RawMessage `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			status = body.Status
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	if err := client.UpdateVideoVisibility(context.Background(), testAccount(), "UC-owned", "yt-video", "scheduled", "2099-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	var privacy, publishAt string
	_ = json.Unmarshal(status["privacyStatus"], &privacy)
	_ = json.Unmarshal(status["publishAt"], &publishAt)
	if privacy != "private" || publishAt != "2099-01-01T00:00:00Z" {
		t.Fatalf("scheduled status=%s", status)
	}
	if err := client.UpdateVideoVisibility(context.Background(), testAccount(), "UC-not-owned", "yt-video", "public", ""); err == nil || !strings.Contains(err.Error(), "does not own") {
		t.Fatalf("foreign channel error=%v", err)
	}
}

func TestListPlaylistsAndAddVideoMembershipIdempotently(t *testing.T) {
	var inserted int
	var seenPage2 bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer access" {
			t.Errorf("authorization header=%q", r.Header.Get("Authorization"))
		}
		switch {
		case r.URL.Path == "/youtube/v3/playlists":
			if r.URL.Query().Get("mine") != "true" {
				t.Errorf("playlist query=%v", r.URL.Query())
			}
			if r.URL.Query().Get("pageToken") == "next" {
				seenPage2 = true
				_, _ = io.WriteString(w, `{"items":[{"id":"PL-owned","snippet":{"title":"Series","description":"Owned list"},"status":{"privacyStatus":"private"}}]}`)
			} else {
				_, _ = io.WriteString(w, `{"nextPageToken":"next","items":[{"id":"PL-first","snippet":{"title":"First"},"status":{"privacyStatus":"unlisted"}}]}`)
			}
		case r.URL.Path == "/youtube/v3/playlistItems" && r.Method == http.MethodGet:
			if r.URL.Query().Get("playlistId") != "PL-owned" || r.URL.Query().Get("videoId") != "yt-video" {
				t.Errorf("membership query=%v", r.URL.Query())
			}
			_, _ = io.WriteString(w, `{"items":[]}`)
		case r.URL.Path == "/youtube/v3/playlistItems" && r.Method == http.MethodPost:
			inserted++
			var body struct {
				Snippet struct {
					PlaylistID string `json:"playlistId"`
					ResourceID struct {
						VideoID string `json:"videoId"`
					} `json:"resourceId"`
				} `json:"snippet"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Snippet.PlaylistID != "PL-owned" || body.Snippet.ResourceID.VideoID != "yt-video" {
				t.Errorf("insert body=%+v", body)
			}
			_, _ = io.WriteString(w, `{"id":"item-new"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	playlists, err := client.ListPlaylists(context.Background(), testAccount())
	if err != nil || len(playlists) != 2 || playlists[1].ID != "PL-owned" || !seenPage2 {
		t.Fatalf("playlists=%+v seenPage2=%v err=%v", playlists, seenPage2, err)
	}
	added, err := client.AddVideoToPlaylist(context.Background(), testAccount(), "PL-owned", "yt-video")
	if err != nil || added.AlreadyPresent || added.PlaylistItemID != "item-new" || inserted != 1 {
		t.Fatalf("added=%+v inserts=%d err=%v", added, inserted, err)
	}
}

func TestAddVideoToPlaylistDoesNotDuplicateMembershipOrAllowForeignPlaylist(t *testing.T) {
	var inserted int
	var membershipExists = true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		switch r.URL.Path {
		case "/youtube/v3/playlists":
			_, _ = io.WriteString(w, `{"items":[{"id":"PL-owned","snippet":{"title":"Owned"}}]}`)
		case "/youtube/v3/playlistItems":
			if r.Method == http.MethodGet {
				if membershipExists {
					_, _ = io.WriteString(w, `{"items":[{"id":"item-existing","snippet":{"resourceId":{"videoId":"yt-video"}}}]}`)
				} else {
					_, _ = io.WriteString(w, `{"items":[]}`)
				}
				return
			}
			inserted++
			_, _ = io.WriteString(w, `{"id":"item-new"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	got, err := client.AddVideoToPlaylist(context.Background(), testAccount(), "PL-owned", "yt-video")
	if err != nil || !got.AlreadyPresent || got.PlaylistItemID != "item-existing" || inserted != 0 {
		t.Fatalf("existing membership=%+v inserts=%d err=%v", got, inserted, err)
	}
	membershipExists = false
	_, err = client.AddVideoToPlaylist(context.Background(), testAccount(), "PL-other", "yt-video")
	if err == nil || !strings.Contains(err.Error(), "not owned") || inserted != 0 {
		t.Fatalf("foreign playlist err=%v inserts=%d", err, inserted)
	}
}

func TestYouTubeAPIErrorsAreActionable(t *testing.T) {
	err := youtubeOperationError("add video to YouTube playlist", http.StatusForbidden, []byte(`{"error":{"errors":[{"reason":"playlistItemsNotAccessible"}]}}`))
	if err == nil || !strings.Contains(err.Error(), "playlist ownership") {
		t.Fatalf("error=%v", err)
	}
	err = youtubeOperationError("list YouTube playlists", http.StatusForbidden, []byte(`{"error":{"errors":[{"reason":"quotaExceeded"}]}}`))
	if err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("error=%v", err)
	}
}

func TestCreatePlaylistDefaultsPrivateAndValidates(t *testing.T) {
	var body map[string]map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/youtube/v3/playlists" || r.URL.Query().Get("part") != "snippet,status" {
			t.Errorf("request=%s %s", r.Method, r.URL)
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.WriteString(w, `{"id":"PL-created","snippet":{"title":"New list","description":"desc"},"status":{"privacyStatus":"private"}}`)
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	got, err := client.CreatePlaylist(context.Background(), testAccount(), " New list ", "desc", "")
	if err != nil || got.ID != "PL-created" || got.Privacy != "private" || body["snippet"]["title"] != "New list" || body["status"]["privacyStatus"] != "private" {
		t.Fatalf("playlist=%+v body=%v err=%v", got, body, err)
	}
	if _, err := client.CreatePlaylist(context.Background(), testAccount(), " ", "", "public"); err == nil {
		t.Fatal("empty title accepted")
	}
	if _, err := client.CreatePlaylist(context.Background(), testAccount(), "title", "", "scheduled"); err == nil {
		t.Fatal("invalid privacy accepted")
	}
}

func TestDeleteVideoVerifiesChannelAndDeletesWith204(t *testing.T) {
	var deleted int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		switch {
		case r.URL.Path == "/youtube/v3/channels":
			_, _ = io.WriteString(w, `{"items":[{"id":"UC-owned"}]}`)
		case r.URL.Path == "/youtube/v3/videos" && r.Method == http.MethodGet:
			if r.URL.Query().Get("id") != "yt-video" {
				t.Errorf("video query=%v", r.URL.Query())
			}
			_, _ = io.WriteString(w, `{"items":[{"id":"yt-video","snippet":{"channelId":"UC-owned"}}]}`)
		case r.URL.Path == "/youtube/v3/videos" && r.Method == http.MethodDelete:
			deleted++
			if r.URL.Query().Get("id") != "yt-video" {
				t.Errorf("delete query=%v", r.URL.Query())
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	if err := client.DeleteVideo(context.Background(), testAccount(), "yt-video"); err != nil || deleted != 1 {
		t.Fatalf("delete count=%d err=%v", deleted, err)
	}
}

func TestDeleteVideoRejectsForeignChannelBeforeDelete(t *testing.T) {
	var deleted int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		if r.URL.Path == "/youtube/v3/channels" {
			_, _ = io.WriteString(w, `{"items":[{"id":"UC-owned"}]}`)
			return
		}
		if r.Method == http.MethodDelete {
			deleted++
			return
		}
		_, _ = io.WriteString(w, `{"items":[{"id":"yt-video","snippet":{"channelId":"UC-other"}}]}`)
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	err := client.DeleteVideo(context.Background(), testAccount(), "yt-video")
	if err == nil || !strings.Contains(err.Error(), "not found on a channel owned") || deleted != 0 {
		t.Fatalf("err=%v deletes=%d", err, deleted)
	}
}

func testAccount() Account {
	return Account{ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh"}
}
