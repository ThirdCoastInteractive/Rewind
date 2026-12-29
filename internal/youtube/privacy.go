package youtube

import (
	"fmt"
	"strings"
	"time"
)

// Privacy is the visibility accepted by publish and video-management calls.
// Scheduled uploads are private until publish_at.
func NormalizePrivacy(privacy, publishAt string, now time.Time) (status, at string, err error) {
	privacy = strings.ToLower(strings.TrimSpace(privacy))
	publishAt = strings.TrimSpace(publishAt)
	if privacy == "" {
		privacy = "private"
	}
	var parsed time.Time
	if publishAt != "" {
		parsed, err = time.Parse(time.RFC3339, publishAt)
		if err != nil {
			return "", "", fmt.Errorf("publish_at must be RFC3339")
		}
		if !parsed.After(now) {
			return "", "", fmt.Errorf("publish_at must be in the future")
		}
		at = parsed.UTC().Format(time.RFC3339)
	}
	switch privacy {
	case "private":
		return "private", at, nil
	case "unlisted":
		if at != "" {
			return "", "", fmt.Errorf("scheduled videos are private until publish_at")
		}
		return "unlisted", "", nil
	case "public":
		if at != "" {
			return "", "", fmt.Errorf("scheduled videos are private until publish_at")
		}
		return "public", "", nil
	case "scheduled":
		if at == "" {
			return "", "", fmt.Errorf("scheduled privacy requires publish_at")
		}
		return "private", at, nil
	default:
		return "", "", fmt.Errorf("privacy must be private, unlisted, public, or scheduled")
	}
}
