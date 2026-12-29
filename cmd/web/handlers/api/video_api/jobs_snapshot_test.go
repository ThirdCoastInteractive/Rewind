package video_api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

func TestVideoJobSnapshotPatchesOnlyChangedSections(t *testing.T) {
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	job := &db.MlJob{ID: id, Kind: "transcribe", Status: "processing"}
	snapshot := videoJobSnapshot{VideoID: id.String(), MLJobs: []*db.MlJob{job}, Media: templates.VideoDetail{ID: id.String(), AssetStates: map[string]string{}}}
	response := func(method, version string, snapshot videoJobSnapshot) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/jobs?version="+version, nil)
		recorder := httptest.NewRecorder()
		if err := patchVideoJobSnapshot(echo.New().NewContext(req, recorder), snapshot); err != nil {
			t.Fatal(err)
		}
		return recorder
	}
	initial := response(http.MethodGet, "", snapshot)
	match := regexp.MustCompile(`"videoJobsVersion":"([^"]+)"`).FindStringSubmatch(initial.Body.String())
	if len(match) != 2 || strings.Count(initial.Body.String(), "event: datastar-patch-elements") != 3 {
		t.Fatalf("initial sections/version missing: %s", initial.Body.String())
	}
	version := match[1]
	if unchanged := response(http.MethodGet, version, snapshot); unchanged.Code != http.StatusNoContent || unchanged.Body.Len() != 0 {
		t.Fatalf("unchanged poll patched DOM: %d %s", unchanged.Code, unchanged.Body.String())
	}
	heartbeat := *job
	heartbeat.LockedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	heartbeat.UpdatedAt = heartbeat.LockedAt
	snapshot.MLJobs = []*db.MlJob{&heartbeat}
	if unchanged := response(http.MethodGet, version, snapshot); unchanged.Code != http.StatusNoContent {
		t.Fatal("heartbeat alone repainted controls")
	}
	snapshot.MLJobs = []*db.MlJob{job}
	snapshot.Media.AssetStates["thumbnail"] = "ready"
	changed := response(http.MethodGet, version, snapshot)
	if strings.Count(changed.Body.String(), "event: datastar-patch-elements") != 1 || !strings.Contains(changed.Body.String(), `id="video-asset-controls"`) || strings.Contains(changed.Body.String(), `id="video-processing"`) {
		t.Fatalf("asset change repainted unrelated sections: %s", changed.Body.String())
	}
	if !strings.Contains(changed.Body.String(), `data-asset-status="Ready"`) {
		t.Fatal("asset status did not refresh")
	}
	blocked := *job
	blocked.Kind, blocked.Status, blocked.WaitReason = "context_windows", "queued", "dependency:audio_events"
	snapshot.MLJobs = []*db.MlJob{&blocked}
	blockedResponse := response(http.MethodGet, "", snapshot)
	if !strings.Contains(blockedResponse.Body.String(), "Waiting for sound events") {
		t.Fatalf("dependency missing from the live processing panel: %s", blockedResponse.Body.String())
	}
	immediate := response(http.MethodPost, "", snapshot)
	if immediate.Code != http.StatusOK || strings.Count(immediate.Body.String(), "event: datastar-patch-elements") != 3 {
		t.Fatal("action response did not refresh local controls immediately")
	}
}
