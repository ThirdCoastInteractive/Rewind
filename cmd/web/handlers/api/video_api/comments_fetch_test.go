package video_api

import (
	"github.com/labstack/echo/v4"
	"net/http/httptest"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
)

func TestManualCommentFetchRequiresSession(t *testing.T) {
	e := echo.New()
	r := httptest.NewRequest("POST", "/api/videos/test/comments/fetch", nil)
	w := httptest.NewRecorder()
	c := e.NewContext(r, w)
	err := HandleFetchVideoComments(auth.NewSessionManager("manual-fetch-test-secret"), nil)(c)
	if err == nil && w.Code < 300 {
		t.Fatalf("unauthenticated request accepted: %d", w.Code)
	}
}
func TestManualCommentControlsQueueSelectedVideo(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	html := renderComp(t, components.CommentSection(components.CommentListData{VideoID: id}))
	mustContain(t, html, "/api/videos/"+id+"/comments/fetch?kind=comments", "/api/videos/"+id+"/comments/fetch?kind=live_chat", "Fetch comments", "Fetch live chat", "Refresh saved comments", "comment-fetch-status-"+id)
	mustNotContain(t, html, "data-init", "@get('/api/videos/"+id+"/comments/fetch")
}
