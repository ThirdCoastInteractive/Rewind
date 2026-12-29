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
	"time"
)

const defaultAnalyticsURL = "https://youtubeanalytics.googleapis.com/v2/reports"

// AnalyticsQuery is deliberately limited to the authenticated channel and a
// bounded date range. Metrics are validated against the supported channel set.
type AnalyticsQuery struct {
	StartDate string
	EndDate   string
	Metrics   []string
	Dimension string
	Limit     int
}

type AnalyticsColumn struct {
	Name       string `json:"name"`
	DataType   string `json:"dataType"`
	ColumnType string `json:"columnType"`
}

type AnalyticsReport struct {
	Kind         string              `json:"kind"`
	ColumnHeader []AnalyticsColumn   `json:"columnHeaders"`
	Rows         [][]json.RawMessage `json:"rows,omitempty"`
}

var supportedChannelMetrics = map[string]struct{}{
	"views": {}, "engagedViews": {}, "estimatedMinutesWatched": {},
	"averageViewDuration": {}, "averageViewPercentage": {},
	"likes": {}, "comments": {}, "shares": {}, "subscribersGained": {},
	"subscribersLost": {}, "videosAddedToPlaylists": {}, "videosRemovedFromPlaylists": {},
}

// Analytics queries YouTube Analytics for the currently authenticated channel.
// It never accepts an ids/channel override, filters, or monetary metrics.
func (c Client) Analytics(ctx context.Context, account Account, query AnalyticsQuery) (AnalyticsReport, error) {
	var result AnalyticsReport
	if strings.TrimSpace(account.ClientID) == "" || strings.TrimSpace(account.ClientSecret) == "" || strings.TrimSpace(account.RefreshToken) == "" {
		return result, fmt.Errorf("youtube_not_configured; connect or reconnect an account with YouTube Analytics access")
	}
	metrics, err := validateAnalyticsQuery(query)
	if err != nil {
		return result, err
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	tokenURL := strings.TrimSpace(c.TokenURL)
	if tokenURL == "" {
		tokenURL = defaultTokenURL
	}
	access, err := refreshAccess(ctx, httpClient, tokenURL, account)
	if err != nil {
		var refreshErr *TokenRefreshError
		if errors.As(err, &refreshErr) && refreshErr.Definitive {
			return result, fmt.Errorf("YouTube refresh token was rejected; reconnect the account and grant YouTube Analytics read access")
		}
		return result, err
	}
	base := strings.TrimSpace(c.AnalyticsURL)
	if base == "" {
		base = defaultAnalyticsURL
	}
	u, err := url.Parse(base)
	if err != nil {
		return result, fmt.Errorf("YouTube Analytics endpoint is invalid")
	}
	params := u.Query()
	params.Set("ids", "channel==MINE")
	params.Set("startDate", query.StartDate)
	params.Set("endDate", query.EndDate)
	params.Set("metrics", strings.Join(metrics, ","))
	if query.Dimension != "" {
		params.Set("dimensions", query.Dimension)
		params.Set("sort", query.Dimension)
	}
	if query.Limit > 0 {
		params.Set("maxResults", fmt.Sprint(query.Limit))
	} else if query.Dimension == "day" {
		params.Set("maxResults", "200")
	}
	u.RawQuery = params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return result, err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := httpClient.Do(req)
	if err != nil {
		return result, fmt.Errorf("YouTube Analytics request failed")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return result, fmt.Errorf("YouTube Analytics response could not be read")
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return result, fmt.Errorf("YouTube Analytics access was denied; reconnect the YouTube account and grant YouTube Analytics read access")
	}
	if resp.StatusCode == http.StatusForbidden {
		type apiReason struct {
			Reason string `json:"reason"`
		}
		var apiErr struct {
			Error struct {
				Details []apiReason `json:"details"`
				Errors  []apiReason `json:"errors"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &apiErr)
		for _, item := range append(apiErr.Error.Details, apiErr.Error.Errors...) {
			switch item.Reason {
			case "SERVICE_DISABLED", "accessNotConfigured":
				return result, fmt.Errorf("YouTube Analytics API is disabled. Enable youtubeanalytics.googleapis.com in the Google Cloud project that owns the connected OAuth client")
			case "ACCESS_TOKEN_SCOPE_INSUFFICIENT", "insufficientPermissions", "insufficientAuthenticationScopes":
				return result, fmt.Errorf("YouTube Analytics access was denied; reconnect the YouTube account and grant YouTube Analytics read access")
			}
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, fmt.Errorf("YouTube Analytics request failed (HTTP %d)", resp.StatusCode)
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return AnalyticsReport{}, fmt.Errorf("YouTube Analytics returned invalid data")
	}
	return result, nil
}

func validateAnalyticsQuery(query AnalyticsQuery) ([]string, error) {
	start, err := time.Parse("2006-01-02", query.StartDate)
	if err != nil || start.Format("2006-01-02") != query.StartDate {
		return nil, fmt.Errorf("start_date must be YYYY-MM-DD")
	}
	end, err := time.Parse("2006-01-02", query.EndDate)
	if err != nil || end.Format("2006-01-02") != query.EndDate {
		return nil, fmt.Errorf("end_date must be YYYY-MM-DD")
	}
	if end.Before(start) || end.Sub(start) > 365*24*time.Hour {
		return nil, fmt.Errorf("date range must be ordered and no longer than 366 inclusive days")
	}
	if start.After(time.Now().UTC().AddDate(0, 0, 1)) {
		return nil, fmt.Errorf("start_date cannot be in the future")
	}
	if len(query.Metrics) == 0 || len(query.Metrics) > 8 {
		return nil, fmt.Errorf("provide 1 to 8 supported metrics")
	}
	metrics := append([]string(nil), query.Metrics...)
	seen := make(map[string]struct{}, len(metrics))
	for i, metric := range metrics {
		metric = strings.TrimSpace(metric)
		if _, ok := supportedChannelMetrics[metric]; !ok {
			return nil, fmt.Errorf("unsupported analytics metric %q", metric)
		}
		if _, ok := seen[metric]; ok {
			return nil, fmt.Errorf("duplicate analytics metric %q", metric)
		}
		seen[metric] = struct{}{}
		metrics[i] = metric
	}
	if query.Dimension != "" && query.Dimension != "day" {
		return nil, fmt.Errorf("dimension must be empty or day")
	}
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if query.Dimension == "day" && days > 200 {
		return nil, fmt.Errorf("daily analytics range must be 200 days or fewer to avoid truncated reports")
	}
	if query.Limit < 0 || query.Limit > 200 {
		return nil, fmt.Errorf("limit must be between 1 and 200")
	}
	if query.Dimension == "day" && query.Limit > 0 && query.Limit < days {
		return nil, fmt.Errorf("limit must cover the requested daily range (%d rows)", days)
	}
	return metrics, nil
}
