package youtube

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/calendar"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

type automaticPublishKey struct{}

// PublishScheduledExport honors a future calendar slot and publishes immediately
// when an approved automatic upload has missed its slot.
func PublishScheduledExport(ctx context.Context, dbc *db.DatabaseConnection, client Client, export Export, shorts bool) (map[string]any, error) {
	if dbc == nil {
		return nil, fmt.Errorf("database is required")
	}
	pack, err := dbc.Queries(ctx).GetStitchYouTubePackaging(ctx, export.ProjectID)
	if err != nil {
		return nil, err
	}
	description, err := scheduledUploadDescription(pack)
	if err != nil {
		return nil, err
	}
	return Publish(context.WithValue(ctx, automaticPublishKey{}, true), dbc, client, export, pack.Title, description, pack.Tags,
		"scheduled", "", pgtype.UUID{}, pack.YoutubePlaylist, "", false, shorts)
}

func scheduledUploadDescription(pack *db.GetStitchYouTubePackagingRow) (string, error) {
	if pack == nil {
		return "", fmt.Errorf("project metadata is missing")
	}
	// Validate the authored description before appending generated chapter lines.
	if err := ValidateUploadMetadata(pack.Title, pack.Description, pack.Tags); err != nil {
		return "", err
	}
	var saved []stitch.YouTubeChapter
	if len(pack.YoutubeChapters) > 0 {
		if err := json.Unmarshal(pack.YoutubeChapters, &saved); err != nil {
			return "", fmt.Errorf("youtube chapters: %w", err)
		}
	}
	chapters := make([]Chapter, 0, len(saved))
	for _, chapter := range saved {
		chapters = append(chapters, Chapter{Title: chapter.Title, StartSeconds: chapter.StartSeconds})
	}
	return WithChapters(pack.Description, chapters)
}

// Publish is the common gate for MCP and browser uploads. The unexported upload
// implementation owns idempotency and records; callers cannot bypass policy.
func Publish(ctx context.Context, dbc *db.DatabaseConnection, client Client, export Export, title, description string, tags []string, privacy, publishAt string, channelID pgtype.UUID, playlist, thumbnail string, notifySubscribers bool, shorts ...bool) (map[string]any, error) {
	if dbc == nil {
		return nil, fmt.Errorf("database is required")
	}
	if strings.TrimSpace(title) == "" {
		title = export.Title
	}
	if err := ValidateUploadMetadata(title, description, tags); err != nil {
		return nil, err
	}
	q := dbc.Queries(ctx)
	recovery := false
	if export.Kind == "stitch" && export.ProjectID.Valid {
		var err error
		recovery, err = q.YouTubeProjectRecoveryAuthorized(ctx, export.ProjectID)
		if err != nil {
			return nil, err
		}
	}
	// Return an existing upload before inspecting the media or interpreting a
	// retry's privacy settings. The atomic claim below rechecks after this read.
	if !reuploadConfirmed(ctx) {
		decision, err := readPublishDecision(ctx, q, export, time.Now())
		if err != nil {
			return nil, err
		}
		if decision.Blocked && !decision.ReconcileOpen {
			return decision.Result, nil
		}
	}
	var slot time.Time
	var hasSlot bool
	if export.ProjectID.Valid {
		var slotErr error
		slot, hasSlot, slotErr = calendar.ProjectPublishAt(ctx, dbc, export.ProjectID)
		if slotErr != nil {
			return nil, slotErr
		}
	}
	// A reupload uses the caller's privacy, time, and notification settings.
	// The calendar slot check is only for a first upload.
	if !recovery && (reuploadConfirmed(ctx) || reconcileAttempt(ctx)) {
		if export.Kind == "stitch" {
			job, err := stitch.NewStore(dbc).GetRenderJob(ctx, export.CreatedBy, export.ID)
			if err != nil {
				return nil, err
			}
			if err := validateStitchUploadCensor(ctx, dbc, job); err != nil {
				return nil, err
			}
		} else if err := validateClipUploadCensor(ctx, dbc, export); err != nil {
			return nil, err
		}
		privacy, publishAt = publishNowIfPast(privacy, publishAt, time.Now())
		return publish(ctx, q, client, export, title, description, tags, privacy, publishAt, channelID, playlist, thumbnail, notifySubscribers)
	}
	if export.ProjectID.Valid && !recovery {
		if !hasSlot {
			return holdResult(export, StateNeedsSlot, ActionAssignSlot, "", "This project has no calendar time. Stop. Assign it with assign_project_to_slot."), nil
		}
		// A future calendar time is the schedule. A time that already passed publishes now.
		if slot.After(time.Now()) {
			publishAt = slot.UTC().Format(time.RFC3339)
			privacy = "scheduled"
		} else {
			publishAt, privacy = "", "public"
		}
		if automatic, _ := ctx.Value(automaticPublishKey{}).(bool); automatic && !slot.After(time.Now()) {
			publishAt, privacy = "", "public"
		}
	}
	privacy, publishAt = publishNowIfPast(privacy, publishAt, time.Now())
	if strings.TrimSpace(title) == "" {
		title = export.Title
	}
	shortIntent := strings.Contains(strings.ToLower(title+" "+strings.Join(tags, " ")), "#shorts") || (len(shorts) > 0 && shorts[0])
	if notifySubscribers && !runtimecfg.Bool(ctx, "publishing.allow_notifications") {
		return nil, fmt.Errorf("subscriber notifications are disabled in Publishing settings")
	}
	probe, err := ffmpeg.Probe(ctx, export.FilePath)
	if err != nil {
		return nil, fmt.Errorf("cannot inspect rendered export: %w", err)
	}
	// YouTube also classifies eligible portrait files without a Shorts tag.
	if aspect, e := DisplayAspect(probe); e == nil && aspect <= 1 && probe.Duration <= 180 {
		shortIntent = true
	}
	if shortIntent {
		if err = ValidateShortsProbe(probe); err != nil {
			return nil, err
		}
		if runtimecfg.Bool(ctx, "publishing.shorts_portrait") {
			if err = ValidatePortraitPreset(probe); err != nil {
				return nil, err
			}
		}
	}
	if strings.TrimSpace(thumbnail) != "" {
		if err = validateThumbnailFile(thumbnail); err != nil {
			return nil, err
		}
	}
	if export.Kind == "stitch" {
		store := stitch.NewStore(dbc)
		job, err := store.GetRenderJob(ctx, export.CreatedBy, export.ID)
		if err != nil {
			return nil, err
		}
		if err = ValidateStitchPublish(ctx, dbc, store, export.CreatedBy, job, PolicyInput{Title: title, Description: description, Tags: tags, NotifySubscribers: notifySubscribers, Shorts: shortIntent}); err != nil {
			return nil, err
		}
		// A cover is applied after the video is accepted. YouTube's thumbnail
		// quota must not block the upload; a missing or unreadable cover is skipped.
		if strings.TrimSpace(thumbnail) == "" {
			found, ferr := projectPublishThumbnail(ctx, dbc, store, export, shortIntent)
			if ferr == nil && validateThumbnailFile(found) == nil {
				thumbnail = found
			}
		}
	} else if err := validateClipUploadCensor(ctx, dbc, export); err != nil {
		return nil, err
	} else if runtimecfg.Bool(ctx, "publishing.forbid_source_links") {
		return nil, fmt.Errorf("this workspace requires project-backed publishing evidence; create a Stitch project from this clip and export it with the required checks")
	}
	result, err := publish(ctx, q, client, export, title, description, tags, privacy, publishAt, channelID, playlist, thumbnail, notifySubscribers)
	if result != nil && result["published"] == true {
		if warning, ok := result["warning"].(string); ok && warning != "" {
			if saveErr := sqlcQueries(dbc.Pool).PublishPolicyPublishArgs(ctx, export.Kind, export.ID, warning); saveErr != nil {
				result["warning"] = appendWarning(warning, "upload warning could not be saved")
			}
		}
	}
	return result, err
}

func publishNowIfPast(privacy, publishAt string, now time.Time) (string, string) {
	publishAt = strings.TrimSpace(publishAt)
	if publishAt == "" {
		return privacy, ""
	}
	parsed, err := time.Parse(time.RFC3339, publishAt)
	if err != nil || parsed.After(now) {
		return privacy, publishAt
	}
	if privacy == "" || privacy == "scheduled" || privacy == "private" {
		return "public", ""
	}
	return privacy, ""
}

// Clip exports currently have no saved censor verification. The source show
// must explicitly allow uncensored files to publish a standalone clip.
func validateClipUploadCensor(ctx context.Context, dbc *db.DatabaseConnection, export Export) error {
	video, err := dbc.Queries(ctx).ClipExportSourceForCensor(ctx, export.ID)
	if err != nil {
		return err
	}
	allowed, err := dbc.Queries(ctx).AllSourcesAllowUncensored(ctx, []pgtype.UUID{video})
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("this clip needs verified censor timing to upload; create a Stitch project and export it with censoring enabled")
	}
	return nil
}
