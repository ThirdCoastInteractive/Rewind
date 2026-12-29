package mcp

import (
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/youtube"
)

func TestYouTubePublishVisibilityIsNotAdminRestricted(t *testing.T) {
	for _, privacy := range []string{"private", "unlisted", "public", "scheduled"} {
		publishAt := ""
		if privacy == "scheduled" {
			publishAt = time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
		}
		if _, _, err := youtube.NormalizePrivacy(privacy, publishAt, time.Now().UTC()); err != nil {
			t.Fatalf("visibility %s should be available to an export-authorized publisher: %v", privacy, err)
		}
	}
}
