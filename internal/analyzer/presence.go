package analyzer

import (
	"context"
	"errors"
	"strings"
)

// ClassifyAvailability maps a yt-dlp availability string, or a fetch error,
// onto videos.availability. reached is false when the attempt says nothing
// about the video (timeout, connection reset, empty failure): callers must
// not write availability in that case, so a network error cannot clear a
// known missing or private state.
//
// state is "" when reached is false. premium_only is stored as members_only
// because the column has no separate premium value; both are gated access.
func ClassifyAvailability(fetchErr error, raw string) (state string, reached bool) {
	if mapped, ok := mapRawAvailability(raw); ok {
		return mapped, true
	}
	if strings.TrimSpace(raw) != "" && fetchErr == nil {
		return "unknown", true
	}
	if fetchErr == nil || strings.TrimSpace(fetchErr.Error()) == "" {
		return "", false
	}
	if transientFetch(fetchErr) {
		return "", false
	}
	msg := strings.ToLower(fetchErr.Error())
	switch {
	case strings.Contains(msg, "members-only"),
		strings.Contains(msg, "members only"),
		strings.Contains(msg, "subscriber_only"),
		strings.Contains(msg, "subscriber-only"):
		return "members_only", true
	case strings.Contains(msg, "private video"),
		strings.Contains(msg, "video is private"):
		return "private", true
	case strings.Contains(msg, "deleted"),
		strings.Contains(msg, "removed"):
		return "deleted", true
	case strings.Contains(msg, "video unavailable"),
		strings.Contains(msg, "unavailable"):
		return "missing", true
	default:
		return "", false
	}
}

func mapRawAvailability(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "public":
		return "public", true
	case "unlisted":
		return "unlisted", true
	case "private":
		return "private", true
	case "subscriber_only", "subscriber-only", "members_only", "members-only":
		return "members_only", true
	case "premium_only", "premium-only":
		return "members_only", true
	case "deleted":
		return "deleted", true
	case "missing":
		return "missing", true
	case "unknown", "needs_auth":
		return "unknown", true
	default:
		return "", false
	}
}

func transientFetch(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "timeout"),
		strings.Contains(msg, "deadline exceeded"),
		strings.Contains(msg, "connection reset"),
		strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "forcibly closed"),
		strings.Contains(msg, "broken pipe"),
		strings.Contains(msg, "no such host"),
		strings.Contains(msg, "network is unreachable"):
		return true
	default:
		return false
	}
}
