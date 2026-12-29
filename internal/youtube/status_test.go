package youtube

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCheckAccountReturnsLiveChannelWithoutSecrets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if r.Form.Get("refresh_token") != "refresh-secret" {
				t.Fatalf("refresh token was not passed to token endpoint")
			}
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
		case "/youtube/v3/channels":
			if r.Header.Get("Authorization") != "Bearer access" || r.URL.Query().Get("mine") != "true" || r.URL.Query().Get("part") != "snippet" {
				t.Fatalf("unexpected channel request: %s %v", r.Header.Get("Authorization"), r.URL.Query())
			}
			_, _ = io.WriteString(w, `{"items":[{"id":"UC-real-channel","snippet":{"title":"My channel"}}]}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	status := (Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}).CheckAccount(context.Background(), Account{
		ClientID: "client-secret-id", ClientSecret: "client-secret", RefreshToken: "refresh-secret",
	})
	if !status.TokenValid || status.NeedsReconnect || status.ChannelID != "UC-real-channel" || status.ChannelName != "My channel" {
		t.Fatalf("unexpected status: %+v", status)
	}
	encoded := status.Message + status.ChannelID + status.ChannelName
	if strings.Contains(encoded, "client-secret") || strings.Contains(encoded, "refresh-secret") || strings.Contains(encoded, "access") {
		t.Fatalf("status exposed credentials: %+v", status)
	}
}

func TestCheckAccountMarksMissingChannelReadPermissionForReconnect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		http.Error(w, `{"error":{"errors":[{"reason":"insufficientPermissions"}]}}`, http.StatusForbidden)
	}))
	defer server.Close()

	status := (Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}).CheckAccount(context.Background(), Account{
		ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh",
	})
	if !status.NeedsReconnect || status.TokenValid || !strings.Contains(status.Message, "channel read permission") {
		t.Fatalf("expected explicit reconnect status for missing channel scope, got %+v", status)
	}
}

func TestCheckAccountDoesNotTreatQuotaFailureAsMissingPermission(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		http.Error(w, `{"error":{"errors":[{"reason":"quotaExceeded"}]}}`, http.StatusForbidden)
	}))
	defer server.Close()

	status := (Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}).CheckAccount(context.Background(), Account{
		ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh",
	})
	if status.NeedsReconnect || status.TokenValid || strings.Contains(status.Message, "reconnect") {
		t.Fatalf("quota failure was reported as a reconnect requirement: %+v", status)
	}
}

func TestCheckAccountRequiresReturnedChannelID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		_, _ = io.WriteString(w, `{"items":[{"id":"","snippet":{"title":"No id"}}]}`)
	}))
	defer server.Close()

	status := (Client{HTTP: server.Client(), TokenURL: server.URL + "/token", APIBase: server.URL + "/youtube/v3"}).CheckAccount(context.Background(), Account{
		ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh",
	})
	if status.TokenValid || !status.NeedsReconnect || status.ChannelID != "" {
		t.Fatalf("status accepted an empty channel id: %+v", status)
	}
}

func TestCheckAccountDistinguishesRefreshTokenRejectionFromTemporaryFailure(t *testing.T) {
	for _, test := range []struct {
		name           string
		status         int
		needsReconnect bool
	}{
		{name: "revoked token", status: http.StatusBadRequest, needsReconnect: true},
		{name: "temporary failure", status: http.StatusBadGateway, needsReconnect: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, `{"error":"invalid_grant"}`, test.status)
			}))
			defer server.Close()
			status := (Client{HTTP: server.Client(), TokenURL: server.URL, APIBase: server.URL + "/youtube/v3"}).CheckAccount(context.Background(), Account{
				ClientID: "id", ClientSecret: "secret", RefreshToken: "refresh",
			})
			if status.NeedsReconnect != test.needsReconnect || status.TokenValid {
				t.Fatalf("unexpected refresh status: %+v", status)
			}
		})
	}
}

func TestAuthURLRequestsUploadAndChannelReadScopes(t *testing.T) {
	parsed, err := url.Parse(AuthURL("client", "https://rewind.example/admin/youtube/callback", "state"))
	if err != nil {
		t.Fatal(err)
	}
	scope := parsed.Query().Get("scope")
	requested := map[string]bool{}
	for _, value := range strings.Fields(scope) {
		requested[value] = true
	}
	if !requested["https://www.googleapis.com/auth/youtube.upload"] || !requested["https://www.googleapis.com/auth/youtube.readonly"] || requested["https://www.googleapis.com/auth/youtube"] {
		t.Fatalf("unexpected OAuth scopes %q", scope)
	}
}
