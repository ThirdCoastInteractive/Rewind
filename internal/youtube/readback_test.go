package youtube

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mockReadback(t *testing.T, ids, items string) Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			fmt.Fprint(w, `{"access_token":"access"}`)
			return
		}
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer access" {
			t.Errorf("unexpected request: %v %v", r.Method, r.URL)
		}
		switch r.URL.Path {
		case "/youtube/v3/channels":
			if r.URL.Query().Get("mine") != "true" {
				t.Error("no ownership check")
			}
			fmt.Fprint(w, `{"items":[{"id":"UC"},{"id":"UC2"}]}`)
		case "/youtube/v3/videos":
			if r.URL.Query().Get("id") != ids || r.URL.Query().Get("part") != "snippet,status,contentDetails" {
				t.Errorf("bad query %v", r.URL)
			}
			fmt.Fprint(w, `{"items":[`+items+`]}`)
		default:
			t.Errorf("unexpected path %v", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
}

func TestReadVideoMetadata(t *testing.T) {
	c := mockReadback(t, "vid", `{"id":"vid","snippet":{"channelId":"UC","title":"An episode","description":"Show notes\r\n0:00 Intro\n2:05 - Hello\n1:03:10 Finale","tags":["a","b"],"thumbnails":{"high":{"url":"abc","width":480}}},"status":{"privacyStatus":"private","publishAt":"2026-12-20T01:00:00Z","uploadStatus":"processed"},"contentDetails":{"hasCustomThumbnail":true}}`)
	got, err := c.ReadVideoMetadata(context.Background(), testAccount(), "vid")
	if err != nil || got.Title != "An episode" || got.PrivacyStatus != "private" || got.PublishAt != "2026-12-20T01:00:00Z" || got.ThumbnailStatus != "custom" || got.Thumbnails["high"].Width != 480 || len(got.Tags) != 2 || len(got.Chapters) != 3 || got.Chapters[1].Title != "Hello" || got.Chapters[2].StartSeconds != 3790 {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestReadVideoMetadataMissingAndForeign(t *testing.T) {
	for _, row := range []string{"", `{"id":"a","snippet":{"channelId":"foreign"}}`, `{"id":"b","snippet":{"channelId":"UC"}}`} {
		c := mockReadback(t, "a", row)
		if _, err := c.ReadVideoMetadata(context.Background(), testAccount(), "a"); err == nil {
			t.Fatalf("accepted %s", row)
		}
	}
	for _, tt := range []struct{ details, status string }{{"{}", "unknown"}, {`{"hasCustomThumbnail":false}`, "automatic"}} {
		c := mockReadback(t, "a", `{"id":"a","snippet":{"channelId":"UC"},"contentDetails":`+tt.details+`}`)
		got, err := c.ReadVideoMetadata(context.Background(), testAccount(), "a")
		if err != nil || got.ThumbnailStatus != tt.status || got.Tags == nil || got.Chapters == nil {
			t.Fatalf("%v %+v", err, got)
		}
	}
}

func TestPrepareRelatedVideo(t *testing.T) {
	for _, tt := range []struct{ privacy, channel, want string }{
		{"public", "UC", "studio_required"}, {"unlisted", "UC", "studio_required"}, {"private", "UC", "parent_not_visible"}, {"public", "UC2", ""},
	} {
		c := mockReadback(t, "short,parent", fmt.Sprintf(`{"id":"parent","snippet":{"channelId":"%s","title":"Full episode"},"status":{"privacyStatus":"%s"}},{"id":"short","snippet":{"channelId":"UC"}}`, tt.channel, tt.privacy))
		got, err := c.PrepareRelatedVideo(context.Background(), testAccount(), "short", "parent")
		if tt.want == "" {
			if err == nil {
				t.Error("accepted cross-channel link")
			}
			continue
		}
		if err != nil || got.Applied || got.Status != tt.want || got.ParentTitle != "Full episode" || !strings.Contains(got.StudioURL, "/short/edit") {
			t.Fatalf("%v %+v", err, got)
		}
	}
}
