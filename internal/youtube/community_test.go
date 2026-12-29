package youtube

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
)

func TestCaptionFileBuildsSRTAndRejectsEmptyCues(t *testing.T) {
	body, err := CaptionFile([]captions.Cue{{Start: 1.5, End: 2, Text: "Hello\nthere"}, {Start: 3, End: 3, Text: "  "}}, "srt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "00:00:01,500 --> 00:00:02,000") || !strings.Contains(string(body), "Hello there") {
		t.Fatalf("srt=%s", body)
	}
	if _, err = CaptionFile(nil, "srt"); err == nil {
		t.Fatal("empty cues accepted")
	}
	if _, err = CaptionFile([]captions.Cue{{Start: 0, End: 1, Text: "Hi"}}, "ass"); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestUpdateVideoSnippetKeepsOmittedFields(t *testing.T) {
	var update map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		switch {
		case r.URL.Path == "/youtube/v3/channels":
			_, _ = io.WriteString(w, `{"items":[{"id":"UC-owned"}]}`)
		case r.URL.Path == "/youtube/v3/videos" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"items":[{"id":"yt-video","snippet":{"channelId":"UC-owned","title":"Old title","description":"Old description","tags":["kept"],"categoryId":"22"}}]}`)
		case r.URL.Path == "/youtube/v3/videos" && r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
				t.Errorf("decode update: %v", err)
			}
			_, _ = io.WriteString(w, `{"id":"yt-video","snippet":{"channelId":"UC-owned","title":"New title","description":"Old description","tags":["kept"],"categoryId":"22"}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	title := "New title"
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	got, err := client.UpdateVideoSnippet(context.Background(), testAccount(), "yt-video", VideoSnippetUpdate{Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "New title" || got.Description != "Old description" || got.CategoryID != "22" || len(got.Tags) != 1 || got.Tags[0] != "kept" {
		t.Fatalf("snippet=%+v", got)
	}
	snippet, _ := update["snippet"].(map[string]any)
	if snippet["description"] != "Old description" || snippet["categoryId"] != "22" {
		t.Fatalf("sent snippet=%v", snippet)
	}
}

func TestUploadCaptionsReplacesSameLanguageAndCommentsStayOnOwnedVideo(t *testing.T) {
	var captionBody string
	var commentBody map[string]any
	var replyBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		switch {
		case r.URL.Path == "/youtube/v3/channels":
			_, _ = io.WriteString(w, `{"items":[{"id":"UC-owned"}]}`)
		case r.URL.Path == "/youtube/v3/videos" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"items":[{"id":"yt-video","snippet":{"channelId":"UC-owned","title":"Owned","categoryId":"22"}}]}`)
		case r.URL.Path == "/youtube/v3/captions" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"items":[{"id":"cap-en","snippet":{"videoId":"yt-video","language":"en","name":"Old"}}]}`)
		case r.URL.Path == "/youtube/v3/captions" && r.Method == http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			captionBody = string(raw)
			if !strings.Contains(r.Header.Get("Content-Type"), "multipart/related") || !strings.Contains(captionBody, `"id":"cap-en"`) {
				t.Errorf("caption update header=%q body=%s", r.Header.Get("Content-Type"), captionBody)
			}
			_, _ = io.WriteString(w, `{"id":"cap-en","snippet":{"videoId":"yt-video","language":"en","name":"Rewind"}}`)
		case r.URL.Path == "/youtube/v3/commentThreads" && r.Method == http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&commentBody); err != nil {
				t.Errorf("comment decode: %v", err)
			}
			_, _ = io.WriteString(w, `{"id":"thread-1","snippet":{"videoId":"yt-video","topLevelComment":{"id":"comment-1","snippet":{"textOriginal":"Hello","authorDisplayName":"Rewind"}}}}`)
		case r.URL.Path == "/youtube/v3/commentThreads" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"items":[{"id":"thread-1","snippet":{"videoId":"yt-video","topLevelComment":{"id":"comment-1","snippet":{"textOriginal":"Hello"}}},"replies":{"comments":[{"id":"reply-1","snippet":{"textOriginal":"Thanks","parentId":"comment-1"}}]}}]}`)
		case r.URL.Path == "/youtube/v3/comments" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"items":[{"id":"comment-1","snippet":{"videoId":"yt-video","textOriginal":"Hello"}}]}`)
		case r.URL.Path == "/youtube/v3/comments" && r.Method == http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&replyBody); err != nil {
				t.Errorf("reply decode: %v", err)
			}
			_, _ = io.WriteString(w, `{"id":"reply-2","snippet":{"parentId":"comment-1","textOriginal":"Reply","videoId":"yt-video"}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}
	track, err := client.UploadCaptions(context.Background(), testAccount(), "yt-video", "en", "", []byte("1\n00:00:00,000 --> 00:00:01,000\nHello\n"))
	if err != nil {
		t.Fatal(err)
	}
	if track.ID != "cap-en" || track.Language != "en" || !strings.Contains(captionBody, "Hello") {
		t.Fatalf("track=%+v body=%s", track, captionBody)
	}
	posted, err := client.PostComment(context.Background(), testAccount(), "yt-video", "Hello")
	if err != nil || posted.ID != "comment-1" || posted.Text != "Hello" {
		t.Fatalf("posted=%+v err=%v", posted, err)
	}
	listed, err := client.ListComments(context.Background(), testAccount(), "yt-video", 0)
	if err != nil || len(listed) != 1 || len(listed[0].Replies) != 1 || listed[0].Replies[0].Text != "Thanks" {
		t.Fatalf("listed=%+v err=%v", listed, err)
	}
	reply, err := client.ReplyToComment(context.Background(), testAccount(), "comment-1", "Reply")
	if err != nil || reply.ID != "reply-2" || reply.ParentID != "comment-1" {
		t.Fatalf("reply=%+v err=%v body=%v", reply, err, replyBody)
	}
}
