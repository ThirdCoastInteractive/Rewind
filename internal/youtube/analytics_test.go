package youtube

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnalyticsUsesOnlyAuthenticatedMineAndBoundedQuery(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/token" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"analytics-access"}`)
			return
		}
		if r.URL.Path != "/reports" || r.Header.Get("Authorization") != "Bearer analytics-access" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		}
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"kind":"youtubeAnalytics#resultTable","columnHeaders":[{"name":"day","dataType":"STRING","columnType":"DIMENSION"},{"name":"views","dataType":"INTEGER","columnType":"METRIC"}],"rows":[["2026-10-01",42]]}`)
	}))
	defer srv.Close()
	client := Client{HTTP: srv.Client(), TokenURL: srv.URL + "/token", AnalyticsURL: srv.URL + "/reports"}
	got, err := client.Analytics(t.Context(), Account{ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh"}, AnalyticsQuery{
		StartDate: "2026-10-01", EndDate: "2026-10-02", Metrics: []string{"views", "likes"}, Dimension: "day", Limit: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "youtubeAnalytics#resultTable" || len(got.Rows) != 1 {
		t.Fatalf("unexpected analytics report: %+v", got)
	}
	if strings.Contains(gotQuery, "channel==") && !strings.Contains(gotQuery, "channel%3D%3DMINE") {
		t.Fatalf("request used a channel other than MINE: %s", gotQuery)
	}
	if !strings.Contains(gotQuery, "ids=channel%3D%3DMINE") || !strings.Contains(gotQuery, "metrics=views%2Clikes") {
		t.Fatalf("missing required bounded report parameters: %s", gotQuery)
	}
}

func TestValidateAnalyticsQueryRejectsUnboundedOrUnsupportedInput(t *testing.T) {
	base := AnalyticsQuery{StartDate: "2026-01-01", EndDate: "2026-01-02", Metrics: []string{"views"}}
	for name, query := range map[string]AnalyticsQuery{
		"unbounded range":            {StartDate: "2024-01-01", EndDate: "2026-01-01", Metrics: []string{"views"}},
		"bad date":                   {StartDate: "01-01-2026", EndDate: "2026-01-02", Metrics: []string{"views"}},
		"unsupported metric":         {StartDate: base.StartDate, EndDate: base.EndDate, Metrics: []string{"estimatedRevenue"}},
		"channel override dimension": {StartDate: base.StartDate, EndDate: base.EndDate, Metrics: []string{"views"}, Dimension: "channel"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := validateAnalyticsQuery(query); err == nil {
				t.Fatal("invalid query was accepted")
			}
		})
	}
}

func TestAnalyticsForbiddenProvidesGuidance(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"disabled service", `{"error":{"details":[{"reason":"SERVICE_DISABLED","metadata":{"consumer":"private-project"}}]}}`, "Enable youtubeanalytics.googleapis.com"},
		{"legacy disabled service", `{"error":{"errors":[{"reason":"accessNotConfigured"}]}}`, "Enable youtubeanalytics.googleapis.com"},
		{"insufficient OAuth scope", `{"error":{"details":[{"reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}`, "reconnect the YouTube account and grant YouTube Analytics read access"},
		{"legacy insufficient permissions", `{"error":{"errors":[{"reason":"insufficientPermissions"}]}}`, "reconnect the YouTube account and grant YouTube Analytics read access"},
		{"unknown forbidden", `{"error":{"message":"private-project","details":[{"reason":"private-project"}]}}`, "YouTube Analytics request failed (HTTP 403)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/token" {
					_, _ = io.WriteString(w, `{"access_token":"access"}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			_, err := (Client{HTTP: srv.Client(), TokenURL: srv.URL + "/token", AnalyticsURL: srv.URL + "/reports"}).Analytics(t.Context(),
				Account{ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh"},
				AnalyticsQuery{StartDate: "2026-10-01", EndDate: "2026-10-01", Metrics: []string{"views"}})
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-project") {
				t.Fatalf("expected sanitized guidance containing %q, got %v", tc.want, err)
			}
		})
	}
}
