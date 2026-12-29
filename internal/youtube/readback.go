package youtube

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type VideoThumbnail struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type DescriptionChapter struct {
	StartSeconds int    `json:"start_seconds"`
	Title        string `json:"title"`
}

// LiveVideoMetadata is an owner-authenticated read, independent of Rewind's
// upload record. A missing hasCustomThumbnail is distinct from false.
type LiveVideoMetadata struct {
	VideoSnippet
	PrivacyStatus      string                    `json:"privacy_status"`
	UploadStatus       string                    `json:"upload_status"`
	PublishAt          string                    `json:"publish_at,omitempty"`
	Chapters           []DescriptionChapter      `json:"chapters"`
	ChaptersSource     string                    `json:"chapters_source"`
	HasCustomThumbnail *bool                     `json:"has_custom_thumbnail"`
	ThumbnailStatus    string                    `json:"thumbnail_status"`
	Thumbnails         map[string]VideoThumbnail `json:"thumbnails"`
}

var chapterStamp = regexp.MustCompile(`^(?:(\d{1,4}):)?(\d{1,2}):([0-5]\d)[ \t]+(.+)$`)
var readbackID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// YouTube exposes timestamp lines in the description, not generated chapters.
func descriptionChapters(description string) []DescriptionChapter {
	chapters := []DescriptionChapter{}
	for _, line := range strings.Split(description, "\n") {
		m := chapterStamp.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		h, _ := strconv.Atoi(m[1])
		minutes, _ := strconv.Atoi(m[2])
		seconds, _ := strconv.Atoi(m[3])
		start := h*3600 + minutes*60 + seconds
		title := strings.TrimSpace(strings.TrimLeft(m[4], "-–—| "))
		if title == "" || (m[1] != "" && minutes >= 60) || (len(chapters) == 0 && start != 0) || (len(chapters) > 0 && start <= chapters[len(chapters)-1].StartSeconds) {
			continue
		}
		chapters = append(chapters, DescriptionChapter{StartSeconds: start, Title: title})
	}
	return chapters
}

func (c Client) ReadVideoMetadata(ctx context.Context, account Account, videoID string) (LiveVideoMetadata, error) {
	id := strings.TrimSpace(videoID)
	items, err := c.readOwnedVideos(ctx, account, id)
	return items[id], err
}

func (c Client) readOwnedVideos(ctx context.Context, account Account, ids ...string) (map[string]LiveVideoMetadata, error) {
	for _, id := range ids {
		if !readbackID.MatchString(id) {
			return nil, fmt.Errorf("expected a YouTube video ID")
		}
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return nil, err
	}
	channels, err := c.authenticatedChannelIDs(ctx, client, access)
	if err != nil {
		return nil, err
	}
	var response struct {
		Items []struct {
			ID      string
			Snippet struct {
				ChannelID, Title, Description, CategoryID string
				Tags                                      []string
				Thumbnails                                map[string]VideoThumbnail
			}
			Status         struct{ PrivacyStatus, UploadStatus, PublishAt string }
			ContentDetails struct{ HasCustomThumbnail *bool }
		}
	}
	q := url.Values{"part": {"snippet,status,contentDetails"}, "id": {strings.Join(ids, ",")}}
	if err := c.requestJSON(ctx, client, http.MethodGet, access, c.apiBase()+"/videos?"+q.Encode(), nil, &response, "read YouTube video metadata"); err != nil {
		return nil, err
	}
	out := make(map[string]LiveVideoMetadata, len(ids))
	for _, v := range response.Items {
		s := v.Snippet
		if !containsString(ids, v.ID) || !containsString(channels, s.ChannelID) {
			return nil, fmt.Errorf("video not owned by the connected YouTube account")
		}
		status := "unknown"
		if custom := v.ContentDetails.HasCustomThumbnail; custom != nil {
			if *custom {
				status = "custom"
			} else {
				status = "automatic"
			}
		}
		out[v.ID] = LiveVideoMetadata{
			VideoSnippet:  VideoSnippet{VideoID: v.ID, ChannelID: s.ChannelID, Title: s.Title, Description: s.Description, CategoryID: s.CategoryID, Tags: append([]string{}, s.Tags...)},
			PrivacyStatus: v.Status.PrivacyStatus, UploadStatus: v.Status.UploadStatus, PublishAt: v.Status.PublishAt,
			Chapters: descriptionChapters(s.Description), ChaptersSource: "description",
			HasCustomThumbnail: v.ContentDetails.HasCustomThumbnail, ThumbnailStatus: status, Thumbnails: s.Thumbnails,
		}
	}
	if len(out) != len(ids) {
		return nil, fmt.Errorf("video not found on a channel owned by the connected YouTube account")
	}
	return out, nil
}

type RelatedVideoPlan struct {
	Applied          bool   `json:"applied"`
	Status           string `json:"status"`
	ShortID          string `json:"short_id"`
	ParentVideoID    string `json:"parent_video_id"`
	ParentTitle      string `json:"parent_title"`
	ParentVisibility string `json:"parent_visibility"`
	StudioURL        string `json:"studio_url"`
	Instructions     string `json:"instructions"`
}

// PrepareRelatedVideo verifies both IDs with one videos.list. videos.update
// has no writable Shorts related-video field. Never report a completed edit.
func (c Client) PrepareRelatedVideo(ctx context.Context, account Account, shortID, parentID string) (RelatedVideoPlan, error) {
	shortID, parentID = strings.TrimSpace(shortID), strings.TrimSpace(parentID)
	if shortID == parentID {
		return RelatedVideoPlan{}, fmt.Errorf("short_id and parent_video_id must be distinct")
	}
	items, err := c.readOwnedVideos(ctx, account, shortID, parentID)
	if err != nil {
		return RelatedVideoPlan{}, err
	}
	parent := items[parentID]
	if items[shortID].ChannelID != parent.ChannelID {
		return RelatedVideoPlan{}, fmt.Errorf("both videos must be on the same YouTube channel")
	}
	plan := RelatedVideoPlan{ShortID: shortID, ParentVideoID: parentID, ParentTitle: parent.Title, ParentVisibility: parent.PrivacyStatus,
		Status: "studio_required", StudioURL: "https://studio.youtube.com/video/" + shortID + "/edit",
		Instructions: "YouTube requires Studio and advanced feature access. In the Short's details, select Related video, choose the parent and save."}
	if parent.PrivacyStatus != "public" && parent.PrivacyStatus != "unlisted" {
		plan.Status = "parent_not_visible"
		plan.Instructions = "The parent must be public or unlisted first. " + plan.Instructions
	}
	return plan, nil
}
