package youtube

import (
	"testing"
	"time"
)

func TestClassifyProjectPublish(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-time.Minute)
	stale := now.Add(-StaleUploadAfter - time.Second)
	cases := []struct {
		name    string
		project string
		holds   []PublishHold
		state   string
		action  string
		video   string
		blocked bool
	}{
		{name: "project id", project: "yt-project", state: StateConfirmedOnYouTube, action: ActionRepairCover, video: "yt-project", blocked: true},
		{name: "uploaded row", holds: []PublishHold{{Status: "uploaded", VideoID: "yt-row", UpdatedAt: fresh}}, state: StateConfirmedOnYouTube, action: ActionRepairCover, video: "yt-row", blocked: true},
		{name: "fresh upload", holds: []PublishHold{{Status: "uploading", UpdatedAt: fresh}}, state: StateAlreadyInProgress, action: ActionWait, blocked: true},
		{name: "authorization is not a running upload", holds: []PublishHold{{Status: "uploading", UpdatedAt: fresh, ReconcileOpen: true}}, state: StateNeedsReconciliation, action: ActionStop, blocked: true},
		{name: "running sibling blocks authorized recovery", holds: []PublishHold{{Status: "unknown", ReconcileOpen: true}, {Status: "uploading", UpdatedAt: fresh}}, state: StateAlreadyInProgress, action: ActionWait, blocked: true},
		{name: "unknown", holds: []PublishHold{{Status: "unknown", VideoID: "yt-maybe", UpdatedAt: fresh}}, state: StateNeedsReconciliation, action: ActionStop, video: "yt-maybe", blocked: true},
		{name: "stale uploading", holds: []PublishHold{{Status: "uploading", UpdatedAt: stale}}, state: StateNeedsReconciliation, action: ActionStop, blocked: true},
		{name: "uploading with id", holds: []PublishHold{{Status: "uploading", VideoID: "yt-half", UpdatedAt: fresh}}, state: StateNeedsReconciliation, action: ActionStop, video: "yt-half", blocked: true},
		{name: "boundary stays in progress", holds: []PublishHold{{Status: "uploading", UpdatedAt: now.Add(-StaleUploadAfter)}}, state: StateAlreadyInProgress, action: ActionWait, blocked: true},
		{name: "failed does not block", holds: []PublishHold{{Status: "failed", UpdatedAt: fresh}}},
		{name: "confirmed beats unknown", holds: []PublishHold{{Status: "uploaded", VideoID: "yt-keep", UpdatedAt: fresh}, {Status: "unknown", UpdatedAt: fresh}}, state: StateConfirmedOnYouTube, action: ActionRepairCover, video: "yt-keep", blocked: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, action, video, blocked := ClassifyProjectPublish(tc.project, tc.holds, now)
			if state != tc.state || action != tc.action || video != tc.video || blocked != tc.blocked {
				t.Fatalf("got %s %s %q blocked=%v", state, action, video, blocked)
			}
		})
	}
}

func TestYouTubeFailureReached(t *testing.T) {
	if youtubeFailureReached("youtube_not_configured") || youtubeFailureReached("youtube token refresh failed") || youtubeFailureReached("export is not ready") {
		t.Fatal("local failures are not youtube.failed events")
	}
	if !youtubeFailureReached("youtube upload session failed") {
		t.Fatal("a rejected upload session is one failure event")
	}
}
