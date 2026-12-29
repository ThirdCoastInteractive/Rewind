package templates

import (
	"regexp"
	"time"

	"thirdcoast.systems/rewind/internal/db"
)

// YouTubeUploadView contains the confirmed upload details shown beside an export.
type YouTubeUploadView struct {
	Kind          string
	ExportID      string
	Status        string
	VideoID       string
	Privacy       string
	ScheduledAt   *time.Time
	UploadedAt    *time.Time
	FileDeletedAt *time.Time
}

var youtubeVideoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// Confirmed reports whether the row contains an acknowledged YouTube upload.
func (u YouTubeUploadView) Confirmed() bool {
	return u.Status == "uploaded" && youtubeVideoIDPattern.MatchString(u.VideoID)
}

// Label describes the stored upload state without treating a missing record as a failure.
func (u YouTubeUploadView) Label() string {
	switch u.Status {
	case "uploading":
		return "Upload in progress"
	case "unknown":
		return "Upload status unknown"
	case "failed":
		return "Upload failed"
	case "uploaded":
		if u.VideoID != "" {
			return "Uploaded"
		}
		return "Upload marked complete; YouTube ID missing"
	case "deleted":
		return "Deleted from YouTube"
	default:
		return "No confirmed upload"
	}
}

// YouTubeURL returns the public watch URL for a confirmed video ID.
func (u YouTubeUploadView) YouTubeURL() string {
	if !u.Confirmed() {
		return ""
	}
	return "https://www.youtube.com/watch?v=" + u.VideoID
}

// StudioURL returns the direct YouTube Studio editor URL for a valid confirmed video ID.
func (u YouTubeUploadView) StudioURL() string {
	if !u.Confirmed() || !youtubeVideoIDPattern.MatchString(u.VideoID) {
		return ""
	}
	return "https://studio.youtube.com/video/" + u.VideoID + "/edit"
}

func youtubeStudioEditURLForTemplate(videoID string) string {
	return (YouTubeUploadView{Status: "uploaded", VideoID: videoID}).StudioURL()
}

// YouTubeUploadFromDB converts a durable upload row to its render model.
func YouTubeUploadFromDB(row *db.YoutubeUpload) YouTubeUploadView {
	view := YouTubeUploadView{Kind: row.ExportKind, ExportID: row.ExportID.String(), Status: row.Status, VideoID: row.YoutubeVideoID, Privacy: row.Privacy}
	if row.ScheduledPublishAt.Valid {
		t := row.ScheduledPublishAt.Time
		view.ScheduledAt = &t
	}
	if row.UploadedAt.Valid {
		t := row.UploadedAt.Time
		view.UploadedAt = &t
	}
	if row.FileDeletedAt.Valid {
		t := row.FileDeletedAt.Time
		view.FileDeletedAt = &t
	}
	return view
}
