package content

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
)

func TestVideoShowMutationRejectsMalformedSignals(t *testing.T) {
	sm := auth.NewSessionManager("video-show-ui-test-secret")
	req := httptest.NewRequest(http.MethodPost, "/videos/11111111-1111-1111-1111-111111111111/shows", strings.NewReader("not-json"))
	req.Header.Set("Content-Type", "application/json")
	ctx := echo.New().NewContext(req, httptest.NewRecorder())
	err := HandleVideoShowLink(sm, nil)(ctx)
	if httpErr, ok := err.(*echo.HTTPError); !ok || httpErr.Code != http.StatusBadRequest {
		t.Fatalf("malformed payload result = %v, want 400", err)
	}
}

func TestShowOptionsForQuerySkipsBlankQuery(t *testing.T) {
	for _, query := range []string{"", "   ", "\t"} {
		got, err := showOptionsForQuery(context.Background(), nil, query)
		if err != nil {
			t.Fatalf("query %q: %v", query, err)
		}
		if len(got) != 0 {
			t.Fatalf("query %q returned %d options", query, len(got))
		}
	}
}

func TestVideoShowOptionsRequiresLogin(t *testing.T) {
	sm := auth.NewSessionManager("video-show-ui-test-secret")
	req := httptest.NewRequest(http.MethodGet, "/videos/11111111-1111-1111-1111-111111111111/show-options?q=show", nil)
	ctx := echo.New().NewContext(req, httptest.NewRecorder())
	err := HandleVideoShowOptions(sm, nil)(ctx)
	if httpErr, ok := err.(*echo.HTTPError); !ok || httpErr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated search result = %v, want 401", err)
	}
}

func TestVideoShowValidationErrorsPatchNoticeAsDatastar(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/videos/11111111-1111-1111-1111-111111111111/shows", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ctx := echo.New().NewContext(req, rec)
	ctx.SetParamNames("id")
	ctx.SetParamValues("11111111-1111-1111-1111-111111111111")
	id, err := common.RequireUUIDParam(ctx, "id")
	if err != nil {
		t.Fatal(err)
	}
	if err := patchShowMutationError(ctx, nil, id, "Video", "Choose a show."); err != nil {
		t.Fatal(err)
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/event-stream") {
		t.Fatalf("content type = %q", got)
	}
	if !strings.Contains(rec.Body.String(), "Choose a show.") || !strings.Contains(rec.Body.String(), "video-shows") {
		t.Fatalf("missing inline validation patch: %s", rec.Body.String())
	}
}
