package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// AccountStatus is a secret-free live view of a YouTube account's authorization.
type AccountStatus struct {
	TokenValid     bool   `json:"token_valid"`
	ChannelID      string `json:"youtube_channel_id,omitempty"`
	ChannelName    string `json:"channel_name,omitempty"`
	NeedsReconnect bool   `json:"needs_reconnect"`
	Message        string `json:"message,omitempty"`
}

type channelListError struct {
	Error struct {
		Errors []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
		Message string `json:"message"`
	} `json:"error"`
}

// CheckAccounts checks a bounded batch of accounts and preserves input order.
func (c Client) CheckAccounts(ctx context.Context, accounts []Account) []AccountStatus {
	statuses := make([]AccountStatus, len(accounts))
	if len(accounts) == 0 {
		return statuses
	}
	type checkJob struct{ index int }
	jobs := make(chan checkJob, len(accounts))
	for i := range accounts {
		jobs <- checkJob{index: i}
	}
	close(jobs)
	workers := min(4, len(accounts))
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if err := ctx.Err(); err != nil {
					statuses[job.index] = AccountStatus{Message: "YouTube status check timed out; retry to check again."}
					continue
				}
				statuses[job.index] = c.CheckAccount(ctx, accounts[job.index])
			}
		}()
	}
	wg.Wait()
	return statuses
}

// CheckAccount refreshes an account token and reads its authenticated channel.
func (c Client) CheckAccount(ctx context.Context, account Account) AccountStatus {
	if strings.TrimSpace(account.ClientID) == "" || strings.TrimSpace(account.ClientSecret) == "" || strings.TrimSpace(account.RefreshToken) == "" {
		return AccountStatus{NeedsReconnect: true, Message: "YouTube account is not connected; connect or reconnect it."}
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	tokenURL := strings.TrimSpace(c.TokenURL)
	if tokenURL == "" {
		tokenURL = defaultTokenURL
	}
	access, err := refreshAccess(ctx, client, tokenURL, account)
	if err != nil {
		var refreshErr *TokenRefreshError
		if errors.As(err, &refreshErr) && refreshErr.Definitive {
			return AccountStatus{NeedsReconnect: true, Message: "YouTube rejected the refresh token; reconnect this account."}
		}
		return AccountStatus{Message: "YouTube token refresh check failed; retry, then reconnect if the error persists."}
	}
	endpoint, err := url.Parse(c.apiBase() + "/channels")
	if err != nil {
		return AccountStatus{Message: "YouTube channel check could not be prepared."}
	}
	query := endpoint.Query()
	query.Set("part", "snippet")
	query.Set("mine", "true")
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return AccountStatus{Message: "YouTube channel check could not be prepared."}
	}
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := client.Do(req)
	if err != nil {
		return AccountStatus{Message: "YouTube channel check failed."}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		return AccountStatus{NeedsReconnect: true, Message: "YouTube rejected the access token; reconnect this account."}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr channelListError
		_ = json.Unmarshal(body, &apiErr)
		for _, item := range apiErr.Error.Errors {
			if item.Reason == "insufficientPermissions" || item.Reason == "insufficientAuthenticationScopes" {
				return AccountStatus{NeedsReconnect: true, Message: "YouTube authorization lacks channel read permission; reconnect this account."}
			}
		}
		if resp.StatusCode == http.StatusForbidden {
			return AccountStatus{Message: "YouTube channel check was denied; verify API access and try again."}
		}
		return AccountStatus{Message: fmt.Sprintf("YouTube channel check failed (HTTP %d).", resp.StatusCode)}
	}
	var result struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				Title string `json:"title"`
			} `json:"snippet"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return AccountStatus{Message: "YouTube channel check returned invalid data."}
	}
	if len(result.Items) == 0 {
		return AccountStatus{NeedsReconnect: true, Message: "No YouTube channel was returned for this account; reconnect or verify the Google account."}
	}
	if strings.TrimSpace(result.Items[0].ID) == "" {
		return AccountStatus{NeedsReconnect: true, Message: "YouTube returned a channel without an id; reconnect this account."}
	}
	return AccountStatus{TokenValid: true, ChannelID: result.Items[0].ID, ChannelName: result.Items[0].Snippet.Title, Message: "YouTube token is valid."}
}
