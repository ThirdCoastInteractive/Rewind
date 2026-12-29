package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"thirdcoast.systems/rewind/pkg/captions"
)

// CaptionTrack is one caption track stored on a YouTube video.
type CaptionTrack struct {
	ID       string `json:"id"`
	VideoID  string `json:"video_id"`
	Language string `json:"language"`
	Name     string `json:"name"`
}

// YouTubeComment is one comment or reply on a video the connected account owns.
type YouTubeComment struct {
	ID          string           `json:"id"`
	VideoID     string           `json:"video_id,omitempty"`
	ParentID    string           `json:"parent_id,omitempty"`
	Text        string           `json:"text"`
	Author      string           `json:"author,omitempty"`
	PublishedAt string           `json:"published_at,omitempty"`
	Replies     []YouTubeComment `json:"replies,omitempty"`
}

// CaptionFile builds an SRT or WebVTT body from cleaned transcript cues.
func CaptionFile(cues []captions.Cue, format string) ([]byte, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "srt"
	}
	cleaned := make([]captions.Cue, 0, len(cues))
	for _, cue := range cues {
		text := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(cue.Text, "\r\n", "\n"), "\n", " "))
		if text == "" || math.IsNaN(cue.Start) || math.IsInf(cue.Start, 0) {
			continue
		}
		if math.IsNaN(cue.End) || math.IsInf(cue.End, 0) || cue.End <= cue.Start {
			cue.End = cue.Start + 0.1
		}
		cue.Text = text
		cleaned = append(cleaned, cue)
	}
	if len(cleaned) == 0 {
		return nil, fmt.Errorf("stored transcript has no timed cues")
	}
	switch format {
	case "srt":
		return formatSRT(cleaned), nil
	case "vtt":
		var buf bytes.Buffer
		if err := captions.WriteVTT(&buf, cleaned); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	default:
		return nil, fmt.Errorf("caption format must be srt or vtt")
	}
}

func formatSRT(cues []captions.Cue) []byte {
	var buf bytes.Buffer
	for i, cue := range cues {
		fmt.Fprintf(&buf, "%d\n%s --> %s\n%s\n\n", i+1, formatSRTTime(cue.Start), formatSRTTime(cue.End), cue.Text)
	}
	return buf.Bytes()
}

func formatSRTTime(seconds float64) string {
	if seconds < 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		seconds = 0
	}
	msTotal := int64(math.Round(seconds * 1000))
	h := msTotal / 3600000
	msTotal %= 3600000
	m := msTotal / 60000
	msTotal %= 60000
	s := msTotal / 1000
	ms := msTotal % 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
}

// UploadCaptions inserts a caption track, or replaces the track for the same language.
func (c Client) UploadCaptions(ctx context.Context, account Account, videoID, language, name string, body []byte) (CaptionTrack, error) {
	videoID = strings.TrimSpace(videoID)
	language = strings.TrimSpace(language)
	name = strings.TrimSpace(name)
	if videoID == "" {
		return CaptionTrack{}, fmt.Errorf("YouTube video id is required")
	}
	if language == "" {
		return CaptionTrack{}, fmt.Errorf("language is required")
	}
	if name == "" {
		name = "Rewind"
	}
	if len(body) == 0 {
		return CaptionTrack{}, fmt.Errorf("caption file is empty")
	}
	if len(body) > 2<<20 {
		return CaptionTrack{}, fmt.Errorf("caption file must be no larger than 2 MiB")
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return CaptionTrack{}, err
	}
	if _, err = c.readOwnedVideo(ctx, client, access, videoID); err != nil {
		return CaptionTrack{}, err
	}
	existing, err := c.captionTrack(ctx, client, access, videoID, language)
	if err != nil {
		return CaptionTrack{}, err
	}
	meta := map[string]any{"snippet": map[string]any{"videoId": videoID, "language": language, "name": name, "isDraft": false}}
	method := http.MethodPost
	if existing.ID != "" {
		method = http.MethodPut
		meta["id"] = existing.ID
	}
	encoded, err := json.Marshal(meta)
	if err != nil {
		return CaptionTrack{}, fmt.Errorf("could not encode YouTube captions")
	}
	mediaType := "text/plain; charset=UTF-8"
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("WEBVTT")) {
		mediaType = "text/vtt; charset=UTF-8"
	}
	boundary := fmt.Sprintf("rewind%x", time.Now().UnixNano())
	payload := captionMultipart(boundary, encoded, mediaType, body)
	endpoint := c.captionUploadEndpoint() + "?part=snippet&uploadType=multipart"
	var created struct {
		ID      string `json:"id"`
		Snippet struct {
			VideoID  string `json:"videoId"`
			Language string `json:"language"`
			Name     string `json:"name"`
		} `json:"snippet"`
	}
	if err := c.requestBytes(ctx, client, method, access, endpoint, "multipart/related; boundary="+boundary, payload, &created, "upload YouTube captions"); err != nil {
		return CaptionTrack{}, err
	}
	if created.ID == "" {
		created.ID = existing.ID
	}
	if created.Snippet.Language == "" {
		created.Snippet.Language = language
	}
	if created.Snippet.Name == "" {
		created.Snippet.Name = name
	}
	if created.Snippet.VideoID == "" {
		created.Snippet.VideoID = videoID
	}
	return CaptionTrack{ID: created.ID, VideoID: created.Snippet.VideoID, Language: created.Snippet.Language, Name: created.Snippet.Name}, nil
}

func (c Client) captionTrack(ctx context.Context, client *http.Client, access, videoID, language string) (CaptionTrack, error) {
	var response struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				VideoID  string `json:"videoId"`
				Language string `json:"language"`
				Name     string `json:"name"`
			} `json:"snippet"`
		} `json:"items"`
	}
	endpoint := c.apiBase() + "/captions?part=snippet&videoId=" + url.QueryEscape(videoID)
	if err := c.requestJSON(ctx, client, http.MethodGet, access, endpoint, nil, &response, "list YouTube captions"); err != nil {
		return CaptionTrack{}, err
	}
	for _, item := range response.Items {
		if strings.EqualFold(item.Snippet.Language, language) {
			return CaptionTrack{ID: item.ID, VideoID: item.Snippet.VideoID, Language: item.Snippet.Language, Name: item.Snippet.Name}, nil
		}
	}
	return CaptionTrack{}, nil
}

func (c Client) captionUploadEndpoint() string {
	if strings.TrimSpace(c.APIBase) != "" {
		return strings.TrimRight(c.APIBase, "/") + "/captions"
	}
	return "https://www.googleapis.com/upload/youtube/v3/captions"
}

func captionMultipart(boundary string, meta []byte, mediaType string, body []byte) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "--%s\r\nContent-Type: application/json; charset=UTF-8\r\n\r\n", boundary)
	buf.Write(meta)
	fmt.Fprintf(&buf, "\r\n--%s\r\nContent-Type: %s\r\n\r\n", boundary, mediaType)
	buf.Write(body)
	fmt.Fprintf(&buf, "\r\n--%s--\r\n", boundary)
	return buf.Bytes()
}

// PostComment adds a top-level comment on a video the connected account owns.
func (c Client) PostComment(ctx context.Context, account Account, videoID, text string) (YouTubeComment, error) {
	videoID = strings.TrimSpace(videoID)
	text, err := commentText(text)
	if err != nil {
		return YouTubeComment{}, err
	}
	if videoID == "" {
		return YouTubeComment{}, fmt.Errorf("YouTube video id is required")
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return YouTubeComment{}, err
	}
	if _, err = c.readOwnedVideo(ctx, client, access, videoID); err != nil {
		return YouTubeComment{}, err
	}
	body, err := json.Marshal(map[string]any{
		"snippet": map[string]any{
			"videoId": videoID,
			"topLevelComment": map[string]any{
				"snippet": map[string]string{"textOriginal": text},
			},
		},
	})
	if err != nil {
		return YouTubeComment{}, fmt.Errorf("could not encode YouTube comment")
	}
	var created struct {
		ID      string `json:"id"`
		Snippet struct {
			VideoID         string `json:"videoId"`
			TopLevelComment struct {
				ID      string      `json:"id"`
				Snippet commentWire `json:"snippet"`
			} `json:"topLevelComment"`
		} `json:"snippet"`
	}
	if err := c.requestJSON(ctx, client, http.MethodPost, access, c.apiBase()+"/commentThreads?part=snippet", body, &created, "post YouTube comment"); err != nil {
		return YouTubeComment{}, err
	}
	comment := commentFromWire(created.Snippet.TopLevelComment.ID, created.Snippet.VideoID, "", created.Snippet.TopLevelComment.Snippet)
	if comment.ID == "" {
		comment.ID = created.ID
	}
	if comment.VideoID == "" {
		comment.VideoID = videoID
	}
	if comment.Text == "" {
		comment.Text = text
	}
	return comment, nil
}

// ListComments returns recent comment threads on a video the connected account owns.
func (c Client) ListComments(ctx context.Context, account Account, videoID string, limit int) ([]YouTubeComment, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return nil, fmt.Errorf("YouTube video id is required")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return nil, err
	}
	if _, err = c.readOwnedVideo(ctx, client, access, videoID); err != nil {
		return nil, err
	}
	query := url.Values{"part": {"snippet,replies"}, "videoId": {videoID}, "maxResults": {fmt.Sprintf("%d", limit)}, "textFormat": {"plainText"}, "order": {"time"}}
	var response struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				VideoID         string `json:"videoId"`
				TopLevelComment struct {
					ID      string      `json:"id"`
					Snippet commentWire `json:"snippet"`
				} `json:"topLevelComment"`
			} `json:"snippet"`
			Replies struct {
				Comments []struct {
					ID      string      `json:"id"`
					Snippet commentWire `json:"snippet"`
				} `json:"comments"`
			} `json:"replies"`
		} `json:"items"`
	}
	endpoint := c.apiBase() + "/commentThreads?" + query.Encode()
	if err := c.requestJSON(ctx, client, http.MethodGet, access, endpoint, nil, &response, "list YouTube comments"); err != nil {
		return nil, err
	}
	out := make([]YouTubeComment, 0, len(response.Items))
	for _, item := range response.Items {
		comment := commentFromWire(item.Snippet.TopLevelComment.ID, item.Snippet.VideoID, "", item.Snippet.TopLevelComment.Snippet)
		if comment.ID == "" {
			comment.ID = item.ID
		}
		for _, reply := range item.Replies.Comments {
			comment.Replies = append(comment.Replies, commentFromWire(reply.ID, item.Snippet.VideoID, comment.ID, reply.Snippet))
		}
		out = append(out, comment)
	}
	return out, nil
}

// ReplyToComment replies to a comment on a video the connected account owns.
func (c Client) ReplyToComment(ctx context.Context, account Account, parentID, text string) (YouTubeComment, error) {
	parentID = strings.TrimSpace(parentID)
	text, err := commentText(text)
	if err != nil {
		return YouTubeComment{}, err
	}
	if parentID == "" {
		return YouTubeComment{}, fmt.Errorf("parent_id is required")
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return YouTubeComment{}, err
	}
	parent, err := c.readComment(ctx, client, access, parentID)
	if err != nil {
		return YouTubeComment{}, err
	}
	if _, err = c.readOwnedVideo(ctx, client, access, parent.VideoID); err != nil {
		return YouTubeComment{}, err
	}
	body, err := json.Marshal(map[string]any{"snippet": map[string]string{"parentId": parentID, "textOriginal": text}})
	if err != nil {
		return YouTubeComment{}, fmt.Errorf("could not encode YouTube reply")
	}
	var created struct {
		ID      string      `json:"id"`
		Snippet commentWire `json:"snippet"`
	}
	if err := c.requestJSON(ctx, client, http.MethodPost, access, c.apiBase()+"/comments?part=snippet", body, &created, "reply to YouTube comment"); err != nil {
		return YouTubeComment{}, err
	}
	comment := commentFromWire(created.ID, parent.VideoID, parentID, created.Snippet)
	if comment.Text == "" {
		comment.Text = text
	}
	if comment.ParentID == "" {
		comment.ParentID = parentID
	}
	return comment, nil
}

type commentWire struct {
	VideoID           string `json:"videoId"`
	ParentID          string `json:"parentId"`
	TextOriginal      string `json:"textOriginal"`
	TextDisplay       string `json:"textDisplay"`
	AuthorDisplayName string `json:"authorDisplayName"`
	PublishedAt       string `json:"publishedAt"`
}

func (c Client) readComment(ctx context.Context, client *http.Client, access, commentID string) (YouTubeComment, error) {
	var response struct {
		Items []struct {
			ID      string      `json:"id"`
			Snippet commentWire `json:"snippet"`
		} `json:"items"`
	}
	endpoint := c.apiBase() + "/comments?part=snippet&id=" + url.QueryEscape(commentID)
	if err := c.requestJSON(ctx, client, http.MethodGet, access, endpoint, nil, &response, "read YouTube comment"); err != nil {
		return YouTubeComment{}, err
	}
	if len(response.Items) != 1 || response.Items[0].ID != commentID || strings.TrimSpace(response.Items[0].Snippet.VideoID) == "" {
		return YouTubeComment{}, fmt.Errorf("YouTube comment %q was not found", commentID)
	}
	item := response.Items[0]
	return commentFromWire(item.ID, item.Snippet.VideoID, item.Snippet.ParentID, item.Snippet), nil
}

func commentFromWire(id, videoID, parentID string, snippet commentWire) YouTubeComment {
	text := snippet.TextOriginal
	if text == "" {
		text = snippet.TextDisplay
	}
	if videoID == "" {
		videoID = snippet.VideoID
	}
	if parentID == "" {
		parentID = snippet.ParentID
	}
	return YouTubeComment{ID: id, VideoID: videoID, ParentID: parentID, Text: text, Author: snippet.AuthorDisplayName, PublishedAt: snippet.PublishedAt}
}

func commentText(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("comment text is required")
	}
	if len([]rune(text)) > 10000 {
		return "", fmt.Errorf("comment text must be at most 10000 characters")
	}
	return text, nil
}

func (c Client) requestBytes(ctx context.Context, client *http.Client, method, access, endpoint, contentType string, body []byte, dest any, operation string) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%s: invalid request", operation)
	}
	req.Header.Set("Authorization", "Bearer "+access)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: request failed", operation)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return youtubeOperationError(operation, resp.StatusCode, raw)
	}
	if dest != nil {
		if err := json.Unmarshal(raw, dest); err != nil {
			return fmt.Errorf("%s: YouTube returned invalid JSON", operation)
		}
	}
	return nil
}
