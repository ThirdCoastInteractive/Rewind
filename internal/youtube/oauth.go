package youtube

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	authEndpoint  = "https://accounts.google.com/o/oauth2/v2/auth"
	tokenEndpoint = "https://oauth2.googleapis.com/token"
	uploadScope   = "https://www.googleapis.com/auth/youtube.upload https://www.googleapis.com/auth/youtube.readonly https://www.googleapis.com/auth/youtube.force-ssl https://www.googleapis.com/auth/yt-analytics.readonly"
)

// AuthURL starts the consent screen. access_type=offline and prompt=consent
// ask Google for a refresh token.
func AuthURL(clientID, redirectURI, state string) string {
	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", uploadScope)
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	q.Set("state", state)
	return authEndpoint + "?" + q.Encode()
}

// SignState binds an account id to this process's session secret.
func SignState(secret, accountID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(accountID))
	return accountID + "." + hex.EncodeToString(mac.Sum(nil))
}

// ParseState checks the callback state and returns the account id.
func ParseState(secret, state string) (string, error) {
	accountID, sig, ok := strings.Cut(state, ".")
	if !ok || accountID == "" || sig == "" {
		return "", fmt.Errorf("invalid oauth state")
	}
	want := SignState(secret, accountID)
	if !hmac.Equal([]byte(state), []byte(want)) {
		return "", fmt.Errorf("invalid oauth state")
	}
	return accountID, nil
}

// Exchange turns an authorization code into a refresh token.
func Exchange(ctx context.Context, client *http.Client, clientID, clientSecret, code, redirectURI, endpoint string) (string, error) {
	if endpoint == "" {
		endpoint = tokenEndpoint
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("redirect_uri", redirectURI)
	form.Set("grant_type", "authorization_code")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("youtube token exchange failed")
	}
	var parsed struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err = json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("youtube token exchange failed")
	}
	if strings.TrimSpace(parsed.RefreshToken) == "" {
		return "", fmt.Errorf("youtube did not return a refresh token")
	}
	return parsed.RefreshToken, nil
}
