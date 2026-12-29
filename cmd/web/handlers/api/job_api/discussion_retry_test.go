package job_api

import (
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
)

func TestManualDiscussionRetryPreservesRequestingActor(t *testing.T) {
	var owner, other pgtype.UUID
	_ = owner.Scan("11111111-1111-1111-1111-111111111111")
	_ = other.Scan("22222222-2222-2222-2222-222222222222")
	for _, kind := range []string{"comments", "live-chat"} {
		job := &db.DownloadJob{Kind: kind, ArchivedBy: owner}
		if err := requireDiscussionRetryActor(job, owner); err != nil {
			t.Fatalf("owner refused: %v", err)
		}
		for _, actor := range []pgtype.UUID{other, {}} {
			err := requireDiscussionRetryActor(job, actor)
			httpErr, ok := err.(*echo.HTTPError)
			if !ok || httpErr.Code != 403 {
				t.Fatalf("kind %s foreign actor accepted: %v", kind, err)
			}
		}
	}
	if err := requireDiscussionRetryActor(&db.DownloadJob{Kind: "video", ArchivedBy: owner}, other); err != nil {
		t.Fatalf("unrelated job behavior changed: %v", err)
	}
}
