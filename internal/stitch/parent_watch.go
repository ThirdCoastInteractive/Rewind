package stitch

import "strings"

const parentWatchLimit = 5000

// ParentWatchLine appends the parent watch URL for a short.
// The line is skipped when it is already present or would pass 5000 runes.
func ParentWatchLine(description, parentYouTubeID string, short bool) string {
	id := strings.TrimSpace(parentYouTubeID)
	if !short || id == "" {
		return description
	}
	description = strings.TrimSpace(description)
	url := "https://youtu.be/" + id
	if strings.Contains(description, url) {
		return description
	}
	line := "Full video: " + url
	next := line
	if description != "" {
		next = description + "\n\n" + line
	}
	if len([]rune(next)) > parentWatchLimit {
		return description
	}
	return next
}
