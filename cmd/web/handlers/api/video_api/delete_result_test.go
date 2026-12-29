package video_api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestDeleteCleanupFailureRemainsVisible(t *testing.T) {
	for _, sse := range []bool{false, true} {
		req := httptest.NewRequest("DELETE", "/api/videos/test", nil)
		if sse {
			req.Header.Set("Datastar-Request", "true")
		}
		rec := httptest.NewRecorder()
		ctx := echo.New().NewContext(req, rec)
		if err := writeDeleteResult(ctx, "test", false, "permission denied"); err != nil {
			t.Fatal(err)
		}
		body := rec.Body.String()
		if strings.Contains(body, "window.location") {
			t.Fatalf("cleanup failure redirected away: %s", body)
		}
		if sse {
			if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, "Files remain on disk") {
				t.Fatalf("missing visible warning: %s", body)
			}
		} else if !strings.Contains(body, `"status":"cleanup_incomplete"`) || !strings.Contains(body, `"disk_deleted":false`) {
			t.Fatalf("partial result reported incorrectly: %s", body)
		}
	}
}

func TestDeleteSuccessRedirects(t *testing.T) {
	req := httptest.NewRequest("DELETE", "/api/videos/test", nil)
	req.Header.Set("Datastar-Request", "true")
	rec := httptest.NewRecorder()
	if err := writeDeleteResult(echo.New().NewContext(req, rec), "test", true, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.Body.String(), "window.location.href") {
		t.Fatal("successful deletion did not redirect")
	}
}
