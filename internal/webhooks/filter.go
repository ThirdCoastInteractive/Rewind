package webhooks

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	EventReady          = "video.ready_for_clipping"
	EventVideoCreated   = "video.created"
	EventDownloadFailed = "video.download_failed"
	EventJobCompleted   = "job.completed"
	EventJobFailed      = "job.failed"
	EventStitchCreated  = "stitch.project_created"
	EventStitchUpdated  = "stitch.project_updated"
	// EventStitchReviewSubmitted is a project entering the review queue.
	EventStitchReviewSubmitted = "stitch.review_submitted"
	// EventStitchReviewSentBack is a project returned to working, with the review note when one was saved.
	EventStitchReviewSentBack = "stitch.review_sent_back"
	// EventStitchReviewApproved is a project marked ready to upload.
	EventStitchReviewApproved = "stitch.review_approved"
	// EventStitchReviewDropped is a project archived from review. The note says not to fix it.
	EventStitchReviewDropped = "stitch.review_dropped"
	// EventStitchReviewReturned is an approved project sent back into the review queue.
	EventStitchReviewReturned = "stitch.review_returned"
	// EventStitchReviewWithdrawn is an agent pulling its own submission back to working.
	EventStitchReviewWithdrawn = "stitch.review_withdrawn"
	// EventStitchReviewReopened is an approved project put back in review because the cover changed.
	EventStitchReviewReopened = "stitch.review_reopened"
	// EventStitchReviewRevised is a saved edit that cleared upload approval.
	EventStitchReviewRevised = "stitch.review_revised"
	// EventStitchReviewUnlocked is an uploaded project returned to working.
	EventStitchReviewUnlocked = "stitch.review_unlocked"
	EventExportCompleted      = "export.completed"
	EventExportFailed         = "export.failed"
	EventLiveStarted          = "live.started"
	EventLiveEnded            = "live.ended"
	EventYouTubePublished     = "youtube.published"
	EventYouTubeFailed        = "youtube.failed"
	EventTest                 = "webhook.test"
)

var knownEvents = map[string]struct{}{
	EventReady:                 {},
	EventVideoCreated:          {},
	EventDownloadFailed:        {},
	EventJobCompleted:          {},
	EventJobFailed:             {},
	EventStitchCreated:         {},
	EventStitchUpdated:         {},
	EventStitchReviewSubmitted: {},
	EventStitchReviewSentBack:  {},
	EventStitchReviewApproved:  {},
	EventStitchReviewDropped:   {},
	EventStitchReviewReturned:  {},
	EventStitchReviewWithdrawn: {},
	EventStitchReviewReopened:  {},
	EventStitchReviewRevised:   {},
	EventStitchReviewUnlocked:  {},
	EventExportCompleted:       {},
	EventExportFailed:          {},
	EventLiveStarted:           {},
	EventLiveEnded:             {},
	EventYouTubePublished:      {},
	EventYouTubeFailed:         {},
	EventTest:                  {},
	"calendar.item_moved":      {}, "calendar.item_displaced": {}, "calendar.item_locked": {}, "calendar.item_unlocked": {},
	"calendar.slot_locked": {}, "calendar.slot_unlocked": {}, "calendar.flag_created": {}, "calendar.flag_claimed": {},
	"calendar.flag_resolved": {}, "calendar.flag_dismissed": {}, "calendar.quota_hit": {},
	"feedback.created": {}, "feedback.replied": {}, "feedback.acked": {}, "feedback.resolved": {},
	"series.proposed": {}, "series.confirmed": {}, "series.updated": {}, "series.paused": {}, "series.locked": {},
	"occurrence.filled": {}, "occurrence.skipped": {}, "occurrence.edited": {}, "occurrence.need_due": {},
	"moment.created": {}, "moment.merged": {}, "topic.updated": {}, "wiki.distill": {},
}

// Filter narrows which events a subscription receives.
// Show matches creator_id or show. Folder matches folder_id.
type Filter struct {
	CreatorID string `json:"creator_id,omitempty"`
	ChannelID string `json:"channel_id,omitempty"`
	Show      string `json:"show,omitempty"`
	FolderID  string `json:"folder_id,omitempty"`
}

// EventChoices is the event catalog a person can subscribe to.
// webhook.test is sent by the test action and is not a subscription choice.
func EventChoices() []string {
	out := make([]string, 0, len(knownEvents))
	for name := range knownEvents {
		if name == EventTest {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// NormalizeTypes accepts * or a list of known event names.
func NormalizeTypes(in []string) ([]string, error) {
	parts := make([]string, 0, len(in))
	for _, item := range in {
		for _, p := range strings.Split(item, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				parts = append(parts, p)
			}
		}
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("event types are required")
	}
	if len(parts) == 1 && parts[0] == "*" {
		return []string{"*"}, nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "*" {
			return nil, fmt.Errorf("* cannot be combined with other event types")
		}
		if _, ok := knownEvents[p]; !ok {
			return nil, fmt.Errorf("unknown event type %s", p)
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out, nil
}

// Wants reports whether this subscription should receive eventType.
// auto_clip always includes video.ready_for_clipping.
func Wants(types []string, autoClip bool, eventType string) bool {
	if autoClip && eventType == EventReady {
		return true
	}
	for _, t := range types {
		t = strings.TrimSpace(t)
		if t == "*" || t == eventType {
			return true
		}
	}
	return false
}

// ParseFilter rejects unknown keys so a typo does not match every event.
func ParseFilter(raw []byte) (Filter, error) {
	if len(bytesTrim(raw)) == 0 || string(raw) == "null" || string(raw) == "{}" {
		return Filter{}, nil
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Filter{}, fmt.Errorf("filter must be an object")
	}
	var f Filter
	for key, value := range probe {
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return Filter{}, fmt.Errorf("filter %s must be a string", key)
		}
		text = strings.TrimSpace(text)
		switch key {
		case "creator_id":
			f.CreatorID = text
		case "channel_id":
			f.ChannelID = text
		case "show":
			f.Show = text
		case "folder", "folder_id":
			if f.FolderID != "" && f.FolderID != text {
				return Filter{}, fmt.Errorf("filter folder is set twice")
			}
			f.FolderID = text
		default:
			return Filter{}, fmt.Errorf("unknown filter %s", key)
		}
	}
	return f, nil
}

func (f Filter) JSON() ([]byte, error) {
	body, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	if string(body) == "null" {
		return []byte("{}"), nil
	}
	return body, nil
}

// Match compares the filter to an event payload. An empty filter matches all.
func (f Filter) Match(data map[string]any) bool {
	if f.CreatorID != "" && !fieldEq(data, "creator_id", f.CreatorID) {
		return false
	}
	if f.ChannelID != "" && !fieldEq(data, "channel_id", f.ChannelID) {
		return false
	}
	if f.Show != "" && !fieldEq(data, "show", f.Show) && !fieldEq(data, "creator_id", f.Show) {
		return false
	}
	if f.FolderID != "" && !fieldEq(data, "folder_id", f.FolderID) && !fieldEq(data, "folder", f.FolderID) {
		return false
	}
	return true
}

func fieldEq(data map[string]any, key, want string) bool {
	if data == nil {
		return false
	}
	got, ok := data[key].(string)
	if !ok {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(got), strings.TrimSpace(want))
}

func bytesTrim(raw []byte) []byte {
	return []byte(strings.TrimSpace(string(raw)))
}
