package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// applyExtras adds the video to a playlist and sets a thumbnail after the
// upload has succeeded. A failure here does not unpublish the video.
func (c Client) applyExtras(ctx context.Context, client *http.Client, access, videoID string, req Request) string {
	var notes []string
	if name := strings.TrimSpace(req.Playlist); name != "" {
		if err := c.addToPlaylist(ctx, client, access, videoID, name); err != nil {
			slog.Warn("youtube playlist", "error", err)
			notes = append(notes, "playlist was not set")
		}
	}
	if path := strings.TrimSpace(req.Thumbnail); path != "" {
		if err := c.setThumbnail(ctx, client, access, videoID, path); err != nil {
			slog.Warn("youtube thumbnail", "error", err)
			notes = append(notes, "thumbnail was not set")
		}
	} else {
		notes = append(notes, "thumbnail was not set: no custom thumbnail supplied")
	}
	return strings.Join(notes, "; ")
}

func (c Client) addToPlaylist(ctx context.Context, client *http.Client, access, videoID, name string) error {
	playlistID, err := c.findOrCreatePlaylist(ctx, client, access, name)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{
		"snippet": map[string]any{
			"playlistId": playlistID,
			"resourceId": map[string]string{
				"kind":    "youtube#video",
				"videoId": videoID,
			},
		},
	})
	if err != nil {
		return err
	}
	return c.postJSON(ctx, client, access, c.apiBase()+"/playlistItems?part=snippet", body)
}

func (c Client) findOrCreatePlaylist(ctx context.Context, client *http.Client, access, name string) (string, error) {
	page := ""
	for i := 0; i < 20; i++ {
		endpoint := c.apiBase() + "/playlists?part=snippet&mine=true&maxResults=50"
		if page != "" {
			endpoint += "&pageToken=" + url.QueryEscape(page)
		}
		var listed struct {
			NextPageToken string `json:"nextPageToken"`
			Items         []struct {
				ID      string `json:"id"`
				Snippet struct {
					Title string `json:"title"`
				} `json:"snippet"`
			} `json:"items"`
		}
		if err := c.getJSON(ctx, client, access, endpoint, &listed); err != nil {
			return "", err
		}
		for _, item := range listed.Items {
			if strings.EqualFold(strings.TrimSpace(item.Snippet.Title), name) && item.ID != "" {
				return item.ID, nil
			}
		}
		if listed.NextPageToken == "" {
			break
		}
		page = listed.NextPageToken
	}
	body, err := json.Marshal(map[string]any{
		"snippet": map[string]any{"title": name},
		"status":  map[string]any{"privacyStatus": "private"},
	})
	if err != nil {
		return "", err
	}
	var created struct {
		ID string `json:"id"`
	}
	if err = c.postJSONInto(ctx, client, access, c.apiBase()+"/playlists?part=snippet,status", body, &created); err != nil {
		return "", err
	}
	if created.ID == "" {
		return "", fmt.Errorf("youtube playlist failed")
	}
	return created.ID, nil
}

func (c Client) setThumbnail(ctx context.Context, client *http.Client, access, videoID, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("thumbnail file is missing")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() <= 0 {
		return fmt.Errorf("thumbnail file is missing")
	}
	endpoint := c.thumbnailEndpoint(videoID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, file)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", thumbnailType(path))
	req.ContentLength = info.Size()
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("youtube thumbnail request failed")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Return the API reason code, never arbitrary upstream text or credentials.
		var detail struct {
			Error struct {
				Errors []struct {
					Reason string `json:"reason"`
				} `json:"errors"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &detail)
		reason := "rejected"
		if len(detail.Error.Errors) > 0 {
			candidate := detail.Error.Errors[0].Reason
			if len(candidate) <= 80 && strings.IndexFunc(candidate, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') }) < 0 {
				reason = candidate
			}
		}
		return fmt.Errorf("youtube thumbnail HTTP %d (%s)", resp.StatusCode, reason)
	}
	return nil
}

func (c Client) apiBase() string {
	if strings.TrimSpace(c.APIBase) != "" {
		return strings.TrimRight(c.APIBase, "/")
	}
	return "https://www.googleapis.com/youtube/v3"
}

func (c Client) thumbnailEndpoint(videoID string) string {
	base := "https://www.googleapis.com/upload/youtube/v3/thumbnails/set"
	if strings.TrimSpace(c.APIBase) != "" {
		base = strings.TrimRight(c.APIBase, "/") + "/thumbnails/set"
	}
	return base + "?videoId=" + url.QueryEscape(videoID)
}

func (c Client) getJSON(ctx context.Context, client *http.Client, access, endpoint string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("youtube playlist failed")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("youtube playlist failed")
	}
	if err = json.Unmarshal(body, dest); err != nil {
		return fmt.Errorf("youtube playlist failed")
	}
	return nil
}

func (c Client) postJSON(ctx context.Context, client *http.Client, access, endpoint string, body []byte) error {
	return c.postJSONInto(ctx, client, access, endpoint, body, nil)
}

func (c Client) postJSONInto(ctx context.Context, client *http.Client, access, endpoint string, body []byte, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("youtube playlist failed")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("youtube playlist failed")
	}
	if dest != nil {
		if err = json.Unmarshal(raw, dest); err != nil {
			return fmt.Errorf("youtube playlist failed")
		}
	}
	return nil
}

func thumbnailType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	default:
		return "image/jpeg"
	}
}
