package download

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

func hasKickDVRCheckpoint(dir string) bool {
	var receipt struct {
		Rendition string `json:"rendition_id"`
		Count     int    `json:"published_count"`
	}
	path := filepath.Join(dir, "rewind-segment-capture.receipt")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 65536 {
		return false
	}
	raw, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(raw, &receipt) == nil &&
		strings.HasPrefix(receipt.Rendition, "dvr-") && receipt.Count > 0
}

// kickVODCandidate returns the channel-scoped VOD URL for a legacy Kick
// livestream source when saved metadata identifies that exact broadcast.
func kickVODCandidate(src string, savedInfo []byte) (candidate, captureID, channelID string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(src))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !isKickHost(u.Hostname()) {
		return "", "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || !strings.EqualFold(parts[0], "livestreams") || parts[1] == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", false
	}

	var saved map[string]any
	if json.Unmarshal(savedInfo, &saved) != nil {
		return "", "", "", false
	}
	captureID, _ = saved["rewind_capture_id"].(string)
	parsedID, err := uuid.Parse(strings.TrimSpace(captureID))
	if err != nil {
		return "", "", "", false
	}
	channelURL, _ := saved["webpage_url"].(string)
	channel, err := kickChannelSlug(channelURL)
	if err != nil {
		return "", "", "", false
	}
	channelID = savedKickChannelID(saved)
	if channelID == "" {
		return "", "", "", false
	}
	return "https://kick.com/" + channel + "/videos/" + parsedID.String(), parsedID.String(), channelID, true
}

func isKickHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "kick.com" || host == "www.kick.com"
}

func kickChannelSlug(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !isKickHost(u.Hostname()) || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("not a Kick channel URL")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 1 || parts[0] == "" || strings.ContainsAny(parts[0], "?#") {
		return "", fmt.Errorf("not a Kick channel URL")
	}
	return parts[0], nil
}

func savedKickChannelID(info map[string]any) string {
	if id, ok := info["channel_id"].(string); ok && strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	if id, ok := info["channel_id"].(float64); ok {
		return fmt.Sprintf("%.0f", id)
	}
	if channel, ok := info["channel"].(map[string]any); ok {
		switch id := channel["id"].(type) {
		case string:
			return strings.TrimSpace(id)
		case float64:
			return fmt.Sprintf("%.0f", id)
		}
	}
	return ""
}

// kickVODMatchesCapture accepts only a completed VOD whose immutable ID and
// channel ID match the values saved with the original live capture.
func kickVODMatchesCapture(raw []byte, captureID, channelID string) bool {
	var info map[string]any
	if json.Unmarshal(raw, &info) != nil {
		return false
	}
	id, _ := info["id"].(string)
	if !strings.EqualFold(strings.TrimSpace(id), strings.TrimSpace(captureID)) {
		return false
	}
	if gotChannel := savedKickChannelID(info); gotChannel == "" || gotChannel != strings.TrimSpace(channelID) {
		return false
	}
	if live, exists := info["is_live"]; exists {
		if isLive, valid := live.(bool); !valid || isLive {
			return false
		}
		return true
	}
	status, _ := info["live_status"].(string)
	return strings.EqualFold(strings.TrimSpace(status), "was_live")
}

func kickVODIsLive(raw []byte) bool {
	var info map[string]any
	if json.Unmarshal(raw, &info) != nil {
		return false
	}
	if live, ok := info["is_live"].(bool); ok && live {
		return true
	}
	status, _ := info["live_status"].(string)
	return strings.EqualFold(strings.TrimSpace(status), "is_live")
}

func preserveKickCaptureIdentity(raw []byte, captureID string) []byte {
	var info map[string]any
	if json.Unmarshal(raw, &info) != nil || info == nil {
		return raw
	}
	info["rewind_capture_id"] = captureID
	out, err := json.Marshal(info)
	if err != nil {
		return raw
	}
	return out
}

// KickRecoveryURL resolves a saved broadcast for a retry. A channel homepage
// can point at a different show and must never be used as the saved recording.
func KickRecoveryURL(src string, savedInfo []byte) (string, bool) {
	if candidate, _, _, ok := kickVODCandidate(src, savedInfo); ok {
		return candidate, true
	}
	if !IsKickVODURL(src) {
		return "", false
	}
	u, err := url.Parse(strings.TrimSpace(src))
	if err != nil || u.User != nil || u.Port() != "" {
		return "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	id, err := uuid.Parse(parts[2])
	if err != nil || id == uuid.Nil || parts[0] == "." || parts[0] == ".." {
		return "", false
	}
	return "https://kick.com/" + url.PathEscape(parts[0]) + "/videos/" + id.String(), true
}

// kickRetryTarget allows a service restart to resume the same live session,
// but never records a later show onto an already linked archive.
func kickRetryTarget(channel, savedSrc string, savedInfo []byte, current *ytdlp.Info) (string, error) {
	if current.CurrentlyLive() && sameKickBroadcast(kickBroadcastFrom(savedSrc, savedInfo), kickBroadcastFrom(channel, current.Raw)) {
		return channel, nil
	}
	if target, ok := KickRecoveryURL(savedSrc, savedInfo); ok {
		return target, nil
	}
	return "", fmt.Errorf("original Kick recording unavailable; cannot verify this channel is still broadcasting the same show")
}
