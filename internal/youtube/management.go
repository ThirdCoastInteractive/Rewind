package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Playlist is a playlist owned by the authenticated YouTube account.
type Playlist struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Privacy     string `json:"privacy_status,omitempty"`
}

// PlaylistMembership reports whether a video was already in a playlist.
type PlaylistMembership struct {
	PlaylistID     string `json:"playlist_id"`
	VideoID        string `json:"video_id"`
	PlaylistItemID string `json:"playlist_item_id"`
	AlreadyPresent bool   `json:"already_present"`
}

// CreatePlaylist creates a playlist owned by the authenticated account.
func (c Client) CreatePlaylist(ctx context.Context, account Account, title, description, privacy string) (Playlist, error) {
	title, description, privacy = strings.TrimSpace(title), strings.TrimSpace(description), strings.TrimSpace(privacy)
	if title == "" || len([]rune(title)) > 150 {
		return Playlist{}, fmt.Errorf("playlist title is required and must be at most 150 characters")
	}
	if len([]rune(description)) > 5000 {
		return Playlist{}, fmt.Errorf("playlist description must be at most 5000 characters")
	}
	if privacy == "" {
		privacy = "private"
	}
	if privacy != "private" && privacy != "unlisted" && privacy != "public" {
		return Playlist{}, fmt.Errorf("playlist privacy must be private, unlisted, or public")
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return Playlist{}, err
	}
	body, err := json.Marshal(map[string]any{"snippet": map[string]string{"title": title, "description": description}, "status": map[string]string{"privacyStatus": privacy}})
	if err != nil {
		return Playlist{}, fmt.Errorf("could not encode YouTube playlist")
	}
	var created struct {
		ID      string `json:"id"`
		Snippet struct {
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"snippet"`
		Status struct {
			Privacy string `json:"privacyStatus"`
		} `json:"status"`
	}
	if err := c.requestJSON(ctx, client, http.MethodPost, access, c.apiBase()+"/playlists?part=snippet,status", body, &created, "create YouTube playlist"); err != nil {
		if ambiguousYouTubeMutation(err) {
			return Playlist{}, fmt.Errorf("%w; the playlist may have been created, so verify the account's playlists before retrying", err)
		}
		return Playlist{}, err
	}
	if created.ID == "" {
		return Playlist{}, fmt.Errorf("YouTube may have created the playlist but returned no id; verify the account's playlists before retrying")
	}
	return Playlist{ID: created.ID, Title: created.Snippet.Title, Description: created.Snippet.Description, Privacy: created.Status.Privacy}, nil
}

// DeleteVideo permanently deletes a video after verifying the account owns its channel and the video belongs to that channel.
func (c Client) DeleteVideo(ctx context.Context, account Account, videoID string) error {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return fmt.Errorf("YouTube video id is required")
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return err
	}
	channels, err := c.authenticatedChannelIDs(ctx, client, access)
	if err != nil {
		return err
	}
	endpoint := c.apiBase() + "/videos?part=snippet&id=" + url.QueryEscape(videoID)
	var response struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				ChannelID string `json:"channelId"`
			} `json:"snippet"`
		} `json:"items"`
	}
	if err := c.requestJSON(ctx, client, http.MethodGet, access, endpoint, nil, &response, "verify YouTube video ownership"); err != nil {
		return err
	}
	if len(response.Items) != 1 || response.Items[0].ID != videoID || !containsString(channels, strings.TrimSpace(response.Items[0].Snippet.ChannelID)) {
		return fmt.Errorf("YouTube video %q was not found on a channel owned by the connected account", videoID)
	}
	if err := c.requestJSON(ctx, client, http.MethodDelete, access, c.apiBase()+"/videos?id="+url.QueryEscape(videoID), nil, nil, "delete YouTube video"); err != nil {
		if ambiguousYouTubeMutation(err) {
			return fmt.Errorf("%w; YouTube may have completed the deletion, so verify the video's status before retrying", err)
		}
		return err
	}
	return nil
}

func ambiguousYouTubeMutation(err error) bool {
	message := err.Error()
	return strings.Contains(message, "request failed") || strings.Contains(message, "invalid JSON") ||
		strings.Contains(message, "HTTP 5") || strings.Contains(message, "HTTP 408")
}

// UpdateVideoVisibility changes visibility or scheduling for a video owned by
// ownedChannelID. Other YouTube status fields are preserved.
func (c Client) UpdateVideoVisibility(ctx context.Context, account Account, ownedChannelID, videoID, privacy, publishAt string) error {
	ownedChannelID = strings.TrimSpace(ownedChannelID)
	videoID = strings.TrimSpace(videoID)
	if ownedChannelID == "" {
		return fmt.Errorf("owned YouTube channel id is required")
	}
	if videoID == "" {
		return fmt.Errorf("YouTube video id is required")
	}
	visibility, scheduledAt, err := NormalizePrivacy(privacy, publishAt, time.Now().UTC())
	if err != nil {
		return err
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return err
	}
	actualChannelIDs, err := c.authenticatedChannelIDs(ctx, client, access)
	if err != nil {
		return err
	}
	if !containsString(actualChannelIDs, ownedChannelID) {
		return fmt.Errorf("connected YouTube account does not own requested channel %q", ownedChannelID)
	}
	endpoint := c.apiBase() + "/videos?part=snippet,status&id=" + url.QueryEscape(videoID)
	var response struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				ChannelID string `json:"channelId"`
			} `json:"snippet"`
			Status map[string]json.RawMessage `json:"status"`
		} `json:"items"`
	}
	if err := c.requestJSON(ctx, client, http.MethodGet, access, endpoint, nil, &response, "read YouTube video"); err != nil {
		return err
	}
	if len(response.Items) != 1 || response.Items[0].ID != videoID {
		return fmt.Errorf("YouTube video %q was not found or is not accessible to this account", videoID)
	}
	item := response.Items[0]
	if item.Snippet.ChannelID != ownedChannelID {
		return fmt.Errorf("YouTube video %q belongs to channel %q, not connected channel %q", videoID, item.Snippet.ChannelID, ownedChannelID)
	}
	status := writableVideoStatus(item.Status)
	if status == nil {
		status = map[string]json.RawMessage{}
	}
	status["privacyStatus"], _ = json.Marshal(visibility)
	if scheduledAt == "" {
		delete(status, "publishAt")
	} else {
		status["publishAt"], _ = json.Marshal(scheduledAt)
	}
	body, err := json.Marshal(map[string]any{"id": videoID, "status": status})
	if err != nil {
		return fmt.Errorf("could not encode YouTube video update")
	}
	return c.requestJSON(ctx, client, http.MethodPut, access, c.apiBase()+"/videos?part=status", body, nil, "update YouTube video visibility")
}

// ListPlaylists returns all playlists owned by the authenticated account.
func (c Client) ListPlaylists(ctx context.Context, account Account) ([]Playlist, error) {
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return nil, err
	}
	return c.listPlaylists(ctx, client, access)
}

func (c Client) listPlaylists(ctx context.Context, client *http.Client, access string) ([]Playlist, error) {
	var playlists []Playlist
	page := ""
	seen := map[string]bool{}
	for pages := 0; pages < 100; pages++ {
		query := url.Values{"part": {"snippet,status"}, "mine": {"true"}, "maxResults": {"50"}}
		if page != "" {
			query.Set("pageToken", page)
		}
		var response struct {
			NextPageToken string `json:"nextPageToken"`
			Items         []struct {
				ID      string `json:"id"`
				Snippet struct {
					Title       string `json:"title"`
					Description string `json:"description"`
				} `json:"snippet"`
				Status struct {
					Privacy string `json:"privacyStatus"`
				} `json:"status"`
			} `json:"items"`
		}
		if err := c.requestJSON(ctx, client, http.MethodGet, access, c.apiBase()+"/playlists?"+query.Encode(), nil, &response, "list YouTube playlists"); err != nil {
			return nil, err
		}
		for _, item := range response.Items {
			if strings.TrimSpace(item.ID) != "" {
				playlists = append(playlists, Playlist{ID: item.ID, Title: item.Snippet.Title, Description: item.Snippet.Description, Privacy: item.Status.Privacy})
			}
		}
		if response.NextPageToken == "" {
			return playlists, nil
		}
		if seen[response.NextPageToken] {
			return nil, fmt.Errorf("YouTube playlist listing returned a repeated page token")
		}
		seen[response.NextPageToken] = true
		page = response.NextPageToken
	}
	return nil, fmt.Errorf("YouTube playlist listing exceeded 100 pages")
}

// AddVideoToPlaylist adds a video to an owned playlist, reusing an existing
// membership when present.
func (c Client) AddVideoToPlaylist(ctx context.Context, account Account, playlistID, videoID string) (PlaylistMembership, error) {
	playlistID, videoID = strings.TrimSpace(playlistID), strings.TrimSpace(videoID)
	if playlistID == "" || videoID == "" {
		return PlaylistMembership{}, fmt.Errorf("YouTube playlist id and video id are required")
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return PlaylistMembership{}, err
	}
	playlists, err := c.listPlaylists(ctx, client, access)
	if err != nil {
		return PlaylistMembership{}, err
	}
	owned := false
	for _, playlist := range playlists {
		if playlist.ID == playlistID {
			owned = true
			break
		}
	}
	if !owned {
		return PlaylistMembership{}, fmt.Errorf("YouTube playlist %q is not owned by the connected account", playlistID)
	}
	query := url.Values{"part": {"id,snippet"}, "playlistId": {playlistID}, "videoId": {videoID}, "maxResults": {"50"}}
	var existing struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				ResourceID struct {
					VideoID string `json:"videoId"`
				} `json:"resourceId"`
			} `json:"snippet"`
		} `json:"items"`
	}
	if err = c.requestJSON(ctx, client, http.MethodGet, access, c.apiBase()+"/playlistItems?"+query.Encode(), nil, &existing, "check YouTube playlist membership"); err != nil {
		return PlaylistMembership{}, err
	}
	for _, item := range existing.Items {
		if item.Snippet.ResourceID.VideoID == videoID && item.ID != "" {
			return PlaylistMembership{PlaylistID: playlistID, VideoID: videoID, PlaylistItemID: item.ID, AlreadyPresent: true}, nil
		}
	}
	body, err := json.Marshal(map[string]any{"snippet": map[string]any{
		"playlistId": playlistID,
		"resourceId": map[string]string{"kind": "youtube#video", "videoId": videoID},
	}})
	if err != nil {
		return PlaylistMembership{}, fmt.Errorf("could not encode YouTube playlist membership")
	}
	var created struct {
		ID string `json:"id"`
	}
	if err = c.requestJSON(ctx, client, http.MethodPost, access, c.apiBase()+"/playlistItems?part=snippet", body, &created, "add video to YouTube playlist"); err != nil {
		return PlaylistMembership{}, err
	}
	if created.ID == "" {
		return PlaylistMembership{}, fmt.Errorf("YouTube accepted playlist membership without returning an item id")
	}
	return PlaylistMembership{PlaylistID: playlistID, VideoID: videoID, PlaylistItemID: created.ID}, nil
}

func (c Client) authenticatedChannelIDs(ctx context.Context, client *http.Client, access string) ([]string, error) {
	var ids []string
	page := ""
	seen := map[string]bool{}
	for pages := 0; pages < 100; pages++ {
		query := url.Values{"part": {"id"}, "mine": {"true"}, "maxResults": {"50"}}
		if page != "" {
			query.Set("pageToken", page)
		}
		var response struct {
			NextPageToken string `json:"nextPageToken"`
			Items         []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		endpoint := c.apiBase() + "/channels?" + query.Encode()
		if err := c.requestJSON(ctx, client, http.MethodGet, access, endpoint, nil, &response, "verify connected YouTube channel"); err != nil {
			return nil, err
		}
		for _, item := range response.Items {
			if id := strings.TrimSpace(item.ID); id != "" {
				ids = append(ids, id)
			}
		}
		if response.NextPageToken == "" {
			if len(ids) == 0 {
				return nil, fmt.Errorf("connected YouTube account did not return an owned channel")
			}
			return ids, nil
		}
		if seen[response.NextPageToken] {
			return nil, fmt.Errorf("YouTube channel ownership returned a repeated page token")
		}
		seen[response.NextPageToken] = true
		page = response.NextPageToken
	}
	return nil, fmt.Errorf("YouTube channel ownership listing exceeded 100 pages")
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func writableVideoStatus(status map[string]json.RawMessage) map[string]json.RawMessage {
	if len(status) == 0 {
		return nil
	}
	// The API returns read-only status fields alongside writable settings. Send
	// only properties accepted by videos.update while preserving existing values.
	allowed := map[string]bool{
		"privacyStatus": true, "publishAt": true, "license": true,
		"embeddable": true, "publicStatsViewable": true,
		"selfDeclaredMadeForKids": true, "containsSyntheticMedia": true,
	}
	filtered := make(map[string]json.RawMessage, len(status))
	for key, value := range status {
		if allowed[key] {
			filtered[key] = value
		}
	}
	return filtered
}

func (c Client) authorizedClient(ctx context.Context, account Account) (*http.Client, string, error) {
	if strings.TrimSpace(account.ClientID) == "" || strings.TrimSpace(account.ClientSecret) == "" || strings.TrimSpace(account.RefreshToken) == "" {
		return nil, "", fmt.Errorf("youtube_not_configured")
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	tokenURL := c.TokenURL
	if tokenURL == "" {
		tokenURL = defaultTokenURL
	}
	access, err := refreshAccess(ctx, client, tokenURL, account)
	if err != nil {
		return nil, "", err
	}
	return client, access, nil
}

func (c Client) requestJSON(ctx context.Context, client *http.Client, method, access, endpoint string, body []byte, dest any, operation string) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return fmt.Errorf("%s: invalid request", operation)
	}
	req.Header.Set("Authorization", "Bearer "+access)
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=UTF-8")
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

func youtubeOperationError(operation string, status int, body []byte) error {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
			Errors  []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &parsed)
	reason := ""
	if len(parsed.Error.Errors) > 0 {
		reason = parsed.Error.Errors[0].Reason
	}
	switch reason {
	case "insufficientPermissions", "forbidden":
		return fmt.Errorf("%s: YouTube denied access; check the connected account's channel and playlist permissions and reconnect with YouTube write access if needed", operation)
	case "playlistItemsNotAccessible":
		return fmt.Errorf("%s: the connected account cannot modify this playlist; verify playlist ownership and reconnect with YouTube write access", operation)
	case "playlistOperationUnsupported":
		return fmt.Errorf("%s: YouTube does not allow videos to be added to this system playlist; choose a regular playlist", operation)
	case "videoAlreadyInAnotherSeriesPlaylist":
		return fmt.Errorf("%s: the video already belongs to a different series playlist", operation)
	case "quotaExceeded", "dailyLimitExceeded":
		return fmt.Errorf("%s: YouTube API quota exceeded; try again after quota resets", operation)
	case "playlistNotFound", "videoNotFound":
		return fmt.Errorf("%s: playlist or video was not found or is not owned by the connected account", operation)
	}
	if status == http.StatusUnauthorized {
		return fmt.Errorf("%s: YouTube authorization expired; reconnect the account", operation)
	}
	if status == http.StatusForbidden {
		return fmt.Errorf("%s: YouTube forbids this operation; verify account permissions and privacy settings", operation)
	}
	if status == http.StatusNotFound {
		return fmt.Errorf("%s: YouTube resource was not found or is not accessible", operation)
	}
	if status == http.StatusBadRequest && strings.TrimSpace(parsed.Error.Message) != "" {
		return fmt.Errorf("%s: YouTube rejected the request: %s", operation, strings.TrimSpace(parsed.Error.Message))
	}
	return fmt.Errorf("%s: YouTube API returned HTTP %d", operation, status)
}
