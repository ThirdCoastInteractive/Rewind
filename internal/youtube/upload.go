package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

const (
	defaultTokenURL  = "https://oauth2.googleapis.com/token"
	defaultUploadURL = "https://www.googleapis.com/upload/youtube/v3/videos"
)

// Account is the channel OAuth material used for one upload.
type Account struct {
	ID           pgtype.UUID
	ClientID     string
	ClientSecret string
	RefreshToken string
}

// Request is one private, unlisted, public, or scheduled upload.
type Request struct {
	FilePath          string
	Title             string
	Description       string
	Tags              []string
	Privacy           string
	PublishAt         string
	NotifySubscribers bool
	Playlist          string
	Thumbnail         string
}

// Result is a video that YouTube accepted.
type Result struct {
	VideoID          string
	ProcessingStatus string
	Warning          string
}

type ambiguousUploadError struct{ err error }

func (e ambiguousUploadError) Error() string { return e.err.Error() }
func (e ambiguousUploadError) Unwrap() error { return e.err }

// TokenRefreshError reports whether YouTube rejected stored OAuth material.
type TokenRefreshError struct {
	StatusCode int
	Definitive bool
}

func (e *TokenRefreshError) Error() string { return "youtube token refresh failed" }

// Client uploads with a refresh token. Tests point TokenURL, UploadURL, and APIBase at a local server.
type Client struct {
	HTTP         *http.Client
	TokenURL     string
	UploadURL    string
	APIBase      string
	AnalyticsURL string
}

// Upload refreshes the access token and performs a resumable YouTube upload.
// It does not upload when the account has no refresh token.
func (c Client) Upload(ctx context.Context, account Account, req Request) (Result, error) {
	return c.upload(ctx, account, req, nil)
}

func (c Client) upload(ctx context.Context, account Account, req Request, accepted func(string) error) (Result, error) {
	if strings.TrimSpace(account.ClientID) == "" || strings.TrimSpace(account.ClientSecret) == "" || strings.TrimSpace(account.RefreshToken) == "" {
		return Result{}, fmt.Errorf("youtube_not_configured")
	}
	privacy, publishAt, err := NormalizePrivacy(req.Privacy, req.PublishAt, time.Now().UTC())
	if err != nil {
		return Result{}, err
	}
	req.Privacy, req.PublishAt = privacy, publishAt
	if err := ValidateUploadMetadata(req.Title, req.Description, req.Tags); err != nil {
		return Result{}, err
	}
	file, err := os.Open(req.FilePath)
	if err != nil {
		return Result{}, fmt.Errorf("export file is missing")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() <= 0 {
		return Result{}, fmt.Errorf("export file is missing")
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: uploadClientTimeout(info.Size())}
	}
	tokenURL := c.TokenURL
	if tokenURL == "" {
		tokenURL = defaultTokenURL
	}
	uploadURL := c.UploadURL
	if uploadURL == "" {
		uploadURL = defaultUploadURL
	}
	access, err := refreshAccess(ctx, httpClient, tokenURL, account)
	if err != nil {
		return Result{}, err
	}
	location, err := startResumable(ctx, httpClient, uploadURL, access, req, info.Size())
	if err != nil {
		return Result{}, err
	}
	result, err := putVideo(ctx, httpClient, location, access, file, info.Size(), contentType(req.FilePath))
	if err != nil {
		return Result{}, ambiguousUploadError{err: err}
	}
	if accepted != nil {
		if err := accepted(result.VideoID); err != nil {
			return result, ambiguousUploadError{err: err}
		}
	}
	processing, err := c.processingStatus(ctx, httpClient, access, result.VideoID)
	result.ProcessingStatus = processing
	if err != nil {
		// The transfer returned an ID. Try the requested cover and playlist even
		// if the separate processing lookup is temporarily unavailable.
		if accepted != nil && (req.Thumbnail != "" || req.Playlist != "") {
			result.Warning = c.applyExtras(ctx, httpClient, access, result.VideoID, req)
		}
		return result, ambiguousUploadError{err: err}
	}
	if processing != "processing" && processing != "succeeded" {
		return result, ambiguousUploadError{err: fmt.Errorf("youtube processing was not accepted: %s", processing)}
	}
	result.Warning = c.applyExtras(ctx, httpClient, access, result.VideoID, req)
	return result, nil
}

// uploadClientTimeout is the ceiling for one resumable upload.
// A fixed half hour expires on a few-gigabyte file over a slow uplink.
// The floor stays at thirty minutes. The cap is six hours.
func uploadClientTimeout(size int64) time.Duration {
	const (
		minBudget   = 30 * time.Minute
		maxBudget   = 6 * time.Hour
		bytesPerMin = 40 << 20
	)
	if size < 1 {
		return minBudget
	}
	minutes := (size + bytesPerMin - 1) / bytesPerMin
	budget := time.Duration(minutes) * 2 * time.Minute
	if budget < minBudget {
		return minBudget
	}
	if budget > maxBudget {
		return maxBudget
	}
	return budget
}

func (c Client) processingStatus(ctx context.Context, client *http.Client, access, videoID string) (string, error) {
	if strings.TrimSpace(videoID) == "" {
		return "", fmt.Errorf("youtube upload returned no video id")
	}
	endpoint := c.apiBase() + "/videos?part=processingDetails&id=" + url.QueryEscape(videoID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("youtube processing status unavailable")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("youtube processing status unavailable")
	}
	var parsed struct {
		Items []struct {
			ID                string `json:"id"`
			ProcessingDetails struct {
				Status string `json:"processingStatus"`
			} `json:"processingDetails"`
		} `json:"items"`
	}
	if err = json.Unmarshal(body, &parsed); err != nil || len(parsed.Items) == 0 || parsed.Items[0].ID != videoID {
		return "", fmt.Errorf("youtube processing status unavailable")
	}
	return strings.ToLower(strings.TrimSpace(parsed.Items[0].ProcessingDetails.Status)), nil
}

func refreshAccess(ctx context.Context, client *http.Client, endpoint string, account Account) (string, error) {
	form := url.Values{}
	form.Set("client_id", account.ClientID)
	form.Set("client_secret", account.ClientSecret)
	form.Set("refresh_token", account.RefreshToken)
	form.Set("grant_type", "refresh_token")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return "", &TokenRefreshError{}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &TokenRefreshError{StatusCode: resp.StatusCode, Definitive: resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized}
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
	}
	if err = json.Unmarshal(body, &parsed); err != nil || parsed.AccessToken == "" {
		return "", &TokenRefreshError{StatusCode: resp.StatusCode}
	}
	return parsed.AccessToken, nil
}

func startResumable(ctx context.Context, client *http.Client, endpoint, access string, req Request, size int64) (string, error) {
	meta := map[string]any{
		"snippet": map[string]any{
			"title":       strings.TrimSpace(req.Title),
			"description": req.Description,
			"tags":        trimTags(req.Tags),
		},
		"status": statusBody(req.Privacy, req.PublishAt),
	}
	body, err := json.Marshal(meta)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("uploadType", "resumable")
	q.Set("part", "snippet,status")
	q.Set("notifySubscribers", fmt.Sprintf("%t", req.NotifySubscribers))
	u.RawQuery = q.Encode()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Authorization", "Bearer "+access)
	httpReq.Header.Set("Content-Type", "application/json; charset=UTF-8")
	httpReq.Header.Set("X-Upload-Content-Type", contentType(req.FilePath))
	httpReq.Header.Set("X-Upload-Content-Length", fmt.Sprintf("%d", size))
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("youtube upload session failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("youtube upload session failed")
	}
	location := resp.Header.Get("Location")
	if location == "" {
		return "", fmt.Errorf("youtube upload session failed")
	}
	return location, nil
}

func putVideo(ctx context.Context, client *http.Client, location, access string, file io.Reader, size int64, content string) (Result, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPut, location, file)
	if err != nil {
		return Result{}, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+access)
	httpReq.Header.Set("Content-Type", content)
	httpReq.ContentLength = size
	resp, err := client.Do(httpReq)
	if err != nil {
		return Result{}, fmt.Errorf("youtube upload failed")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, fmt.Errorf("youtube upload failed")
	}
	var parsed struct {
		ID string `json:"id"`
	}
	if err = json.Unmarshal(body, &parsed); err != nil || parsed.ID == "" {
		return Result{}, fmt.Errorf("youtube upload failed")
	}
	return Result{VideoID: parsed.ID}, nil
}

func statusBody(privacy, publishAt string) map[string]any {
	status := map[string]any{"privacyStatus": privacy}
	if publishAt != "" {
		status["publishAt"] = publishAt
	}
	return status
}

func trimTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if len(tag) > 500 {
			tag = tag[:500]
		}
		out = append(out, tag)
		if len(out) == 30 {
			break
		}
	}
	return out
}

func contentType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	default:
		if ext := filepath.Ext(path); ext != "" {
			if kind := mime.TypeByExtension(ext); strings.HasPrefix(kind, "video/") {
				return kind
			}
		}
		return "video/mp4"
	}
}
