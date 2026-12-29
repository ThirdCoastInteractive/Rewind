package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/calendar"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/toolerr"
	"thirdcoast.systems/rewind/internal/youtube"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

const publishStitchYouTubeDescription = "Upload an owned ready stitch render through Rewind's shared YouTube upload tracker. Requires mcp:write and project access. A first upload uses the calendar time and stays private until that time. No calendar time on a first upload returns needs_slot and allowed_action assign_project_to_slot and does not upload. A reupload ignores the calendar and uses privacy, publish_at, and notify_subscribers from this call. shorts=true checks the rendered video is portrait or square and no longer than 180 seconds. notify_subscribers defaults to false; choose it according to current workspace policy. If privacy is omitted, private is used until the calendar time schedules the upload. Description and at least one nonblank tag are required for every upload, including reuploads. Optional description and tags overrides replace the stored project text; omit them to use the saved metadata. Missing saved metadata blocks the upload. A portrait short whose parent has a YouTube id gets a Full video watch URL appended when that URL is not already in the description and the result still fits in 5000 characters. description is at most 5000 characters before chapters are appended. Thumbnail choice is explicit thumbnail_id, else the project-selected thumbnail, else a rendered cover matching the output format, else legacy thumbnail_path. A confirmed upload with explicit thumbnail_id and without confirm updates only its thumbnail. Repeated calls return the existing YouTube video without another upload, including private, scheduled, unlisted, public, or unavailable videos. Set confirm=true only when the user explicitly requests another copy; never use it to retry an interrupted call or change visibility or scheduling. Check thumbnail_status and warning in the response. Confirmed uploads are recorded and the local export file is kept. Use list_not_uploaded to find finished exports without a confirmed upload. End screens are not available in the YouTube Data API. force uploads when the channel quota says can_upload is false. Without force, a full quota returns QUOTA_EXCEEDED with resets_at and does not upload. The response state is needs_slot, scheduled_in_rewind, confirmed_on_youtube, already_in_progress, needs_reconciliation, or external_drift, with allowed_action and retryable. allowed_action publish_export_to_youtube means project recovery is already authorized: use authorized_export_id (the newest ready export) with that tool to consume it once. If latest_export_id is returned, use it instead of the older requested export. For needs_reconciliation without a known YouTube id, use authorize_youtube_upload_recovery with project_id and a reason after checking the prior outcome; then publish authorized_export_id. Other retryable false results are final: assign a slot, repair the cover, wait, or stop. Do not treat those as an error to retry. Uncensored uploads require all source shows to be marked uncensored. Other exports need verified censor timing."

type publishStitchYouTubeArgs struct {
	ProjectID         string    `json:"project_id"`
	JobID             string    `json:"job_id"`
	Privacy           string    `json:"privacy,omitempty" jsonschema:"private, unlisted, public, or scheduled; defaults to private"`
	PublishAt         string    `json:"publish_at,omitempty"`
	Playlist          *string   `json:"playlist,omitempty"`
	ThumbnailPath     string    `json:"thumbnail_path,omitempty"`
	ThumbnailID       string    `json:"thumbnail_id,omitempty"`
	Description       *string   `json:"description,omitempty" jsonschema:"Optional upload description, at most 5000 characters. Omitted keeps the project description."`
	Tags              *[]string `json:"tags,omitempty" jsonschema:"Optional upload tags. Omitted keeps the project tags."`
	Shorts            bool      `json:"shorts,omitempty" jsonschema:"Validate the render as a Short; must be portrait or square and 180 seconds or shorter"`
	NotifySubscribers bool      `json:"notify_subscribers,omitempty" jsonschema:"Notify subscribers after upload; defaults to false"`
	Force             bool      `json:"force,omitempty" jsonschema:"Upload even when today's channel quota says can_upload is false"`
	Confirm           bool      `json:"confirm,omitempty" jsonschema:"Explicitly create another YouTube video from the existing file, regardless of current visibility. Only when the user requests another copy; never for retries, scheduling, or visibility changes."`
}

type youtubeUploadMetadata struct {
	Title             string                  `json:"title"`
	Description       string                  `json:"description"`
	Tags              []string                `json:"tags"`
	Playlist          string                  `json:"playlist"`
	Privacy           string                  `json:"privacy"`
	Chapters          []stitch.YouTubeChapter `json:"chapters"`
	PublishAt         string                  `json:"publish_at,omitempty"`
	ThumbnailPath     string                  `json:"thumbnail_path,omitempty"`
	NotifySubscribers bool                    `json:"notify_subscribers"`
	Shorts            bool                    `json:"shorts,omitempty"`
}

type youtubePublishInput struct {
	Title             string
	Description       string
	Tags              []string
	Chapters          []stitch.YouTubeChapter
	Playlist          string
	OutputPath        string
	Status            string
	Privacy           string
	PublishAt         string
	Thumbnail         string
	NotifySubscribers bool
	Shorts            bool
}

func registerYouTubePublishTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "publish_stitch_youtube", Description: publishStitchYouTubeDescription}, publishStitchYouTubeMCP(dbc))
	registerListNotUploadedTool(srv, dbc)
	registerYouTubeRecoveryTool(srv, dbc)
	registerYouTubeRecoveryTool(srv, dbc)
}

func publishStitchYouTubeMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *publishStitchYouTubeArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *publishStitchYouTubeArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil || strings.TrimSpace(a.ProjectID) == "" || strings.TrimSpace(a.JobID) == "" {
			return nil, nil, fmt.Errorf("project_id and job_id are required")
		}
		project, err := uuid.Parse(a.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		jobID, err := uuid.Parse(a.JobID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid job_id")
		}
		if raw := strings.TrimSpace(a.PublishAt); raw != "" {
			if _, err := time.Parse(time.RFC3339, raw); err != nil {
				return nil, nil, fmt.Errorf("publish_at must be an RFC3339 timestamp")
			}
		}
		owner := tokenFrom(ctx).UserID
		pid := pgtype.UUID{Bytes: project, Valid: true}
		store := stitch.NewStore(dbc)
		if _, err = store.ResolveOwner(ctx, owner, pid); err != nil {
			return nil, nil, err
		}
		job, err := store.GetRenderJob(ctx, owner, pgtype.UUID{Bytes: jobID, Valid: true})
		if err != nil {
			return nil, nil, err
		}
		if !job.ProjectID.Valid || job.ProjectID.Bytes != project {
			return nil, nil, fmt.Errorf("render job does not belong to project")
		}
		if a.Confirm {
			ctx = youtube.WithReuploadConfirm(ctx)
		}
		// An explicit thumbnail on a confirmed upload repairs that video's cover.
		// Do not revalidate/rerender an old export or create a duplicate video.
		if strings.TrimSpace(a.ThumbnailID) != "" && !a.Confirm {
			previous, lookupErr := dbc.Queries(ctx).GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "stitch", ExportID: job.ID})
			if lookupErr == nil && previous.Status == "uploaded" {
				path, pathErr := resolveStitchPublishThumbnail(ctx, dbc, owner, pid, a)
				if pathErr != nil {
					return nil, nil, pathErr
				}
				result, repairErr := youtube.RepairThumbnail(ctx, dbc, youtube.Client{}, youtube.Export{Kind: "stitch", ID: job.ID, ProjectID: pid, CreatedBy: owner}, path)
				if repairErr != nil {
					return nil, nil, repairErr
				}
				return jsonResult(result)
			}
			if lookupErr != nil && lookupErr != pgx.ErrNoRows {
				return nil, nil, lookupErr
			}
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("stitch project not found")
		}
		pack, err := dbc.Queries(ctx).GetStitchYouTubePackaging(ctx, pid)
		if err != nil {
			return nil, nil, err
		}
		in, err := youtubePublishInputFrom(pack, job.FilePath, job.Status, publishArgsWithParent(ctx, dbc, pid, pack.Description, a))
		if err != nil {
			return nil, nil, err
		}
		if err := validatePublishPolicy(ctx, dbc, store, owner, job, in); err != nil {
			return nil, nil, err
		}
		thumbPath, err := resolveStitchPublishThumbnail(ctx, dbc, owner, pid, a)
		if err != nil {
			return nil, nil, err
		}
		if thumbPath != "" {
			in.Thumbnail = thumbPath
		}
		got, err := assembleYouTubePublish(in)
		if err != nil {
			return nil, nil, err
		}
		if stitchDBReady(dbc) {
			already, uploadedErr := stitchExportAlreadyUploaded(ctx, dbc, job.ID)
			if uploadedErr != nil {
				return nil, nil, uploadedErr
			}
			if !already {
				// Quota is a read. A refusal must not increment today's used count.
				if blocked, blockErr := refusePublishQuota(ctx, dbc, a.Force); blocked != nil || blockErr != nil {
					return blocked, nil, blockErr
				}
			}
			if uploaded := publishReadyStitchYouTube(ctx, dbc, job, got); uploaded != nil {
				if !already {
					if blocked, blockErr := finishPublishQuota(ctx, dbc, uuidString(pid), a.Force, uploaded); blocked != nil || blockErr != nil {
						return blocked, nil, blockErr
					}
				}
				return jsonResult(uploaded)
			}
		}
		return jsonResult(got)
	}
}

func resolveStitchPublishThumbnail(ctx context.Context, dbc *db.DatabaseConnection, caller, project pgtype.UUID, args *publishStitchYouTubeArgs) (string, error) {
	if args == nil {
		return "", nil
	}
	legacy := strings.TrimSpace(args.ThumbnailPath)
	if id := strings.TrimSpace(args.ThumbnailID); id != "" {
		u, e := uuid.Parse(id)
		if e != nil {
			return "", fmt.Errorf("invalid thumbnail_id")
		}
		return stitchThumbnailAssetPath(ctx, dbc, caller, project, pgtype.UUID{Bytes: u, Valid: true})
	}
	q := dbc.Queries(ctx)
	selected, e := q.GetProjectSelectedThumbnail(ctx, project)
	if e != nil && e != pgx.ErrNoRows {
		return "", e
	}
	if e == nil && selected.Valid {
		return stitchThumbnailAssetPath(ctx, dbc, caller, project, selected)
	}
	preset := "yt"
	if args.Shorts {
		preset = "short"
	}
	row, e := q.GetNewestRenderedThumbnailByPreset(ctx, &db.GetNewestRenderedThumbnailByPresetParams{ProjectID: project, SizePreset: preset})
	if e != nil && e != pgx.ErrNoRows {
		return "", e
	}
	if e == nil && row != nil && row.ID.Valid {
		return stitchThumbnailAssetPath(ctx, dbc, caller, project, row.ID)
	}
	return legacy, nil
}

func resolveExportPublishThumbnail(ctx context.Context, dbc *db.DatabaseConnection, caller pgtype.UUID, export youtube.Export, thumbnailID, thumbnailPath string) (string, error) {
	if strings.TrimSpace(thumbnailID) == "" {
		return strings.TrimSpace(thumbnailPath), nil
	}
	if !export.ProjectID.Valid {
		return "", fmt.Errorf("thumbnail_id requires a stitch project on the export")
	}
	return resolveCallerThumbnail(ctx, dbc, caller, uuidString(export.ProjectID), thumbnailID, "")
}

func stitchThumbnailAssetPath(ctx context.Context, dbc *db.DatabaseConnection, caller, project, selected pgtype.UUID) (string, error) {
	row, e := dbc.Queries(ctx).GetStitchThumbnail(ctx, selected)
	if e != nil {
		return "", fmt.Errorf("thumbnail not found")
	}
	if row.ProjectID != project || row.Status != "rendered" || !row.AssetID.Valid {
		return "", fmt.Errorf("thumbnail must be rendered and belong to the project")
	}
	assetID := row.AssetID
	if pin, ok := stitch.NewStore(dbc).CoverPinForThumbnail(ctx, project, selected); ok {
		assetID = pin
	}
	asset, e := stitch.NewStore(dbc).GetAsset(ctx, caller, project, assetID)
	if e != nil {
		return "", fmt.Errorf("thumbnail asset is unavailable")
	}
	return asset.Path, nil
}

// publishReadyStitchYouTube uploads when a stored account exists.
// A nil result keeps the not-configured metadata response.
func publishReadyStitchYouTube(ctx context.Context, dbc *db.DatabaseConnection, job stitch.RenderJob, preview map[string]any) map[string]any {
	meta, _ := preview["metadata"].(youtubeUploadMetadata)
	if meta.Shorts {
		if err := validateYouTubeShortsMedia(ctx, job.FilePath); err != nil {
			return map[string]any{"published": false, "error": err.Error(), "metadata": meta}
		}
	}
	chapters := make([]youtube.Chapter, 0, len(meta.Chapters))
	for _, chapter := range meta.Chapters {
		chapters = append(chapters, youtube.Chapter{Title: chapter.Title, StartSeconds: chapter.StartSeconds})
	}
	description, err := youtube.WithChapters(meta.Description, chapters)
	if err != nil {
		return map[string]any{"published": false, "error": err.Error(), "metadata": meta}
	}
	privacy := strings.TrimSpace(meta.Privacy)
	if privacy == "" {
		privacy = "private"
		if meta.PublishAt != "" {
			privacy = "scheduled"
		}
	}
	token := tokenFrom(ctx)
	var owner pgtype.UUID
	if token != nil {
		owner = token.UserID
	}
	result, err := youtube.Publish(ctx, dbc, youtube.Client{}, youtube.Export{
		Kind:      "stitch",
		ID:        job.ID,
		CreatedBy: owner,
		ProjectID: job.ProjectID,
		Title:     meta.Title,
		FilePath:  job.FilePath,
	}, meta.Title, description, meta.Tags, privacy, meta.PublishAt, pgtype.UUID{}, meta.Playlist, meta.ThumbnailPath, meta.NotifySubscribers, meta.Shorts)
	if result == nil {
		if err == nil {
			err = fmt.Errorf("youtube upload failed")
		}
		return map[string]any{"published": false, "error": err.Error(), "metadata": meta}
	}
	result["metadata"] = meta
	if result["published"] == true {
		if _, ok := result["message"]; !ok {
			result["message"] = "Uploaded with " + privacy + " visibility."
		}
	}
	return result
}

func publishArgsWithParent(ctx context.Context, dbc *db.DatabaseConnection, project pgtype.UUID, stored string, args *publishStitchYouTubeArgs) *publishStitchYouTubeArgs {
	if dbc == nil || !project.Valid {
		return args
	}
	parent, err := dbc.Queries(ctx).GetStitchPublishParent(ctx, project)
	if err != nil || parent == nil {
		return args
	}
	short := parent.Portrait || (args != nil && args.Shorts)
	description := stored
	if args != nil && args.Description != nil {
		description = *args.Description
	}
	next := stitch.ParentWatchLine(description, parent.ParentYoutubeID, short)
	if next == description {
		return args
	}
	copied := publishStitchYouTubeArgs{}
	if args != nil {
		copied = *args
	}
	copied.Description = &next
	return &copied
}

func youtubePublishInputFrom(pack *db.GetStitchYouTubePackagingRow, outputPath, status string, args *publishStitchYouTubeArgs) (youtubePublishInput, error) {
	if pack == nil {
		return youtubePublishInput{}, fmt.Errorf("stitch project not found")
	}
	chapters, err := youtubeChapters(pack.YoutubeChapters)
	if err != nil {
		return youtubePublishInput{}, err
	}
	description := pack.Description
	tags := pack.Tags
	playlist := pack.YoutubePlaylist
	publishAt := ""
	thumb := ""
	privacy := ""
	if args != nil {
		if args.Description != nil {
			description = strings.TrimSpace(*args.Description)
		}
		if args.Tags != nil {
			tags = *args.Tags
		}
		if args.Playlist != nil {
			playlist = *args.Playlist
		}
		privacy = args.Privacy
		thumb = args.ThumbnailPath
	}
	if len([]rune(description)) > 5000 {
		return youtubePublishInput{}, fmt.Errorf("description must be at most 5000 characters")
	}
	privacy = strings.ToLower(strings.TrimSpace(privacy))
	if args != nil {
		publishAt = strings.TrimSpace(args.PublishAt)
	}
	if publishAt != "" {
		if parsed, parseErr := time.Parse(time.RFC3339, publishAt); parseErr == nil && !parsed.After(time.Now()) {
			publishAt = ""
			if privacy == "" || privacy == "scheduled" || privacy == "private" {
				privacy = "public"
			}
		}
	}
	if privacy == "" {
		privacy = "private"
		if publishAt != "" {
			privacy = "scheduled"
		}
	}
	_, publishAt, err = youtube.NormalizePrivacy(privacy, publishAt, time.Now().UTC())
	if err != nil {
		return youtubePublishInput{}, err
	}
	return youtubePublishInput{
		Title:             pack.Title,
		Description:       description,
		Tags:              tags,
		Chapters:          chapters,
		Playlist:          playlist,
		Privacy:           privacy,
		OutputPath:        outputPath,
		Status:            status,
		PublishAt:         publishAt,
		Thumbnail:         thumb,
		NotifySubscribers: args != nil && args.NotifySubscribers,
		Shorts:            args != nil && args.Shorts,
	}, nil
}

func youtubeChapters(raw []byte) ([]stitch.YouTubeChapter, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return []stitch.YouTubeChapter{}, nil
	}
	var chapters []stitch.YouTubeChapter
	if err := json.Unmarshal(raw, &chapters); err != nil {
		return nil, fmt.Errorf("youtube chapters: %w", err)
	}
	if chapters == nil {
		return []stitch.YouTubeChapter{}, nil
	}
	return chapters, nil
}

func validateYouTubeShortsMedia(ctx context.Context, path string) error {
	return youtube.ValidateShortsMedia(ctx, path)
}
func validateYouTubeShortsProbe(probe *ffmpeg.ProbeResult) error {
	return youtube.ValidateShortsProbe(probe)
}
func youtubeDisplayAspect(probe *ffmpeg.ProbeResult) (float64, error) {
	return youtube.DisplayAspect(probe)
}

// youtubeCredentialConfigured reports whether an environment variable is being
// treated as a YouTube client. It stays false. Uploads use a stored
// youtube_accounts row. YOUTUBE_REFRESH_TOKEN alone must not call the network.
func youtubeCredentialConfigured() bool {
	return false
}

// youtubeSidecarPath matches writeYouTubeSidecar: the output stem plus .youtube.json.
func youtubeSidecarPath(outputPath string) string {
	return strings.TrimSuffix(outputPath, filepath.Ext(outputPath)) + ".youtube.json"
}

func assembleYouTubePublish(in youtubePublishInput) (map[string]any, error) {
	if in.Status != string(db.ExportStatusReady) || strings.TrimSpace(in.OutputPath) == "" {
		return nil, fmt.Errorf("render is not ready")
	}
	privacy := strings.ToLower(strings.TrimSpace(in.Privacy))
	if privacy == "" {
		privacy = "private"
		if strings.TrimSpace(in.PublishAt) != "" {
			privacy = "scheduled"
		}
	}
	_, publishAt, err := youtube.NormalizePrivacy(privacy, in.PublishAt, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	body, err := stitch.MarshalYouTubeExport(in.Title, in.Description, in.Playlist, in.Tags, in.Chapters)
	if err != nil {
		return nil, err
	}
	var meta youtubeUploadMetadata
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil, err
	}
	meta.PublishAt = publishAt
	meta.Privacy = privacy
	meta.ThumbnailPath = strings.TrimSpace(in.Thumbnail)
	meta.NotifySubscribers = in.NotifySubscribers
	meta.Shorts = in.Shorts
	if youtubeCredentialConfigured() {
		return nil, fmt.Errorf("youtube upload client is not available")
	}
	out := map[string]any{
		"error":     "youtube_not_configured",
		"published": false,
		"message":   "YouTube is not configured. Nothing was uploaded and the video is not live.",
		"metadata":  meta,
	}
	if _, err := os.Stat(in.OutputPath); err == nil {
		out["sidecar_path"] = youtubeSidecarPath(in.OutputPath)
	}
	return out, nil
}

var (
	calendarRangeFrom = time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC)
	calendarRangeTo   = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

func stitchExportAlreadyUploaded(ctx context.Context, dbc *db.DatabaseConnection, exportID pgtype.UUID) (bool, error) {
	if !stitchDBReady(dbc) || !exportID.Valid {
		return false, nil
	}
	previous, err := dbc.Queries(ctx).GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "stitch", ExportID: exportID})
	if err == pgx.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return previous != nil && previous.Status == "uploaded", nil
}

func refusePublishQuota(ctx context.Context, dbc *db.DatabaseConnection, force bool) (*mcpsdk.CallToolResult, error) {
	if force {
		return nil, nil
	}
	svc, channelID, err := calendarWithChannel(ctx, dbc, "")
	if err != nil {
		return nil, err
	}
	quota, err := svc.Quota(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if quota.CanUpload {
		return nil, nil
	}
	te := toolerr.New("QUOTA_EXCEEDED", "daily upload limit reached")
	if quota.ResetsAt != "" {
		te.Current = map[string]any{"resets_at": quota.ResetsAt}
	}
	blocked, _, err := codedErrorResult(te)
	return blocked, err
}

func finishPublishQuota(ctx context.Context, dbc *db.DatabaseConnection, projectID string, force bool, result map[string]any) (*mcpsdk.CallToolResult, error) {
	// The transfer survives a disconnected MCP client. Its calendar and quota
	// writes must survive that same disconnect after YouTube accepts the file.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if result == nil || result["published"] == true {
		if result != nil && result["published"] == true {
			return recordPublishSuccess(ctx, dbc, projectID, force, result)
		}
		return nil, nil
	}
	message, _ := result["error"].(string)
	if message == "" || message == "youtube_not_configured" || !youtubeDailyLimit(message) {
		return nil, nil
	}
	svc, channelID, err := calendarWithChannel(ctx, dbc, "")
	if err != nil {
		return nil, err
	}
	youtubeID, status, publishAt := publishResultFields(result)
	if err = svc.RecordPublishAttempt(ctx, channelID, projectID, youtubeID, status, publishAt, true, force); err != nil {
		blocked, _, blockErr := codedErrorResult(err)
		return blocked, blockErr
	}
	quota, qErr := svc.Quota(ctx, channelID)
	resets := ""
	if qErr == nil {
		resets = quota.ResetsAt
	}
	te := toolerr.New("QUOTA_EXCEEDED", "YouTube daily upload limit")
	if resets != "" {
		te.Current = map[string]any{"resets_at": resets}
	}
	blocked, _, err := codedErrorResult(te)
	return blocked, err
}

func recordPublishSuccess(ctx context.Context, dbc *db.DatabaseConnection, projectID string, force bool, result map[string]any) (*mcpsdk.CallToolResult, error) {
	youtubeID, status, publishAt := publishResultFields(result)
	if strings.TrimSpace(youtubeID) == "" {
		return nil, nil
	}
	svc, channelID, err := calendarWithChannel(ctx, dbc, "")
	if err != nil {
		result["warning"] = joinPublishWarning(result["warning"], err.Error())
		return nil, nil
	}
	if err = svc.RecordPublishAttempt(ctx, channelID, projectID, youtubeID, status, publishAt, false, force); err != nil {
		result["warning"] = joinPublishWarning(result["warning"], err.Error())
	}
	return nil, nil
}

func publishResultFields(result map[string]any) (youtubeID, status, publishAt string) {
	youtubeID = firstString(result, "youtube_video_id")
	publishAt = firstString(result, "publish_at")
	privacy := firstString(result, "privacy")
	if meta, ok := result["metadata"].(youtubeUploadMetadata); ok {
		if privacy == "" {
			privacy = meta.Privacy
		}
		if publishAt == "" {
			publishAt = meta.PublishAt
		}
	}
	status = "scheduled"
	if strings.EqualFold(strings.TrimSpace(privacy), "public") {
		status = "published"
	}
	if youtubeID == "" && result["published"] != true {
		status = "failed"
	}
	return youtubeID, status, publishAt
}

func youtubeDailyLimit(message string) bool {
	low := strings.ToLower(message)
	return strings.Contains(low, "uploadlimitexceeded") || strings.Contains(low, "dailylimitexceeded") || strings.Contains(low, "quota")
}

func joinPublishWarning(existing any, extra string) string {
	prev, _ := existing.(string)
	prev = strings.TrimSpace(prev)
	extra = strings.TrimSpace(extra)
	if prev == "" {
		return extra
	}
	if extra == "" || strings.Contains(prev, extra) {
		return prev
	}
	return prev + "; " + extra
}

func loadCalendarItems(ctx context.Context, dbc *db.DatabaseConnection) (*calendar.Service, string, []map[string]any, error) {
	svc, channelID, err := calendarWithChannel(ctx, dbc, "")
	if err != nil {
		return nil, "", nil, err
	}
	view, err := svc.GetCalendar(ctx, channelID, calendarRangeFrom, calendarRangeTo, nil, nil)
	if err != nil {
		return nil, "", nil, err
	}
	items, err := calendarItemMaps(view)
	if err != nil {
		return nil, "", nil, err
	}
	return svc, channelID, items, nil
}

func calendarItemMaps(view any) ([]map[string]any, error) {
	obj := asJSONMap(view)
	for _, key := range []string{"items", "Items"} {
		raw, ok := obj[key]
		if !ok || raw == nil {
			continue
		}
		blob, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		var items []map[string]any
		if err := json.Unmarshal(blob, &items); err != nil {
			return nil, err
		}
		if items == nil {
			return []map[string]any{}, nil
		}
		return items, nil
	}
	return []map[string]any{}, nil
}

func itemForProject(items []map[string]any, projectID string) (map[string]any, bool) {
	for _, item := range items {
		if sameUUID(firstString(item, "project_id", "ProjectID"), projectID) {
			return item, true
		}
	}
	return nil, false
}

func itemForYouTube(items []map[string]any, videoID string) (map[string]any, bool) {
	want := strings.TrimSpace(videoID)
	if want == "" {
		return nil, false
	}
	for _, item := range items {
		if strings.EqualFold(firstString(item, "youtube_video_id", "YouTubeVideoID", "YoutubeVideoID"), want) {
			return item, true
		}
	}
	return nil, false
}

func calendarItemLocked(item map[string]any) bool {
	if firstString(item, "youtube_video_id", "YouTubeVideoID", "YoutubeVideoID") != "" {
		return true
	}
	switch strings.ToLower(firstString(item, "status", "Status")) {
	case "scheduled", "published":
		return true
	}
	return firstBool(item, "human_locked", "HumanLocked") || firstBool(item, "locked", "Locked")
}

func asJSONMap(v any) map[string]any {
	if v == nil {
		return map[string]any{}
	}
	if obj, ok := v.(map[string]any); ok {
		return obj
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return map[string]any{}
	}
	return obj
}

func firstString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s := scalarString(m[key]); s != "" {
			return s
		}
	}
	return ""
}

func scalarString(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case nil:
		return ""
	default:
		raw, err := json.Marshal(t)
		if err != nil {
			return ""
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func firstBool(m map[string]any, keys ...string) bool {
	for _, key := range keys {
		if on, ok := m[key].(bool); ok && on {
			return true
		}
	}
	return false
}

func sameUUID(a, b string) bool {
	left, leftErr := uuid.Parse(strings.TrimSpace(a))
	right, rightErr := uuid.Parse(strings.TrimSpace(b))
	if leftErr == nil && rightErr == nil {
		return left == right
	}
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) && strings.TrimSpace(a) != ""
}
