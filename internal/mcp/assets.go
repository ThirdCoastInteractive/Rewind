package mcp

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

type videoAssetsArgs struct {
	VideoID string `json:"video_id" jsonschema:"Archived video UUID. An unknown id is not found."`
}

// registerAssetTools registers get_video_assets. The parent wires this into NewServer.
func registerAssetTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_video_assets",
		Description: "Read the derived media files for one video: status, queued_at, queue position, updated_at, and last_error, plus the probe container, codecs, and faststart. Unknown video_id is not found. partial is true when probe or faststart could not be read.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *videoAssetsArgs) (*mcpsdk.CallToolResult, any, error) {
		out, err := videoAssets(ctx, dbc, a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(out)
	})
}

func videoAssets(ctx context.Context, dbc *db.DatabaseConnection, videoID string) (map[string]any, error) {
	id, err := optionalUUID(videoID)
	if err != nil || !id.Valid {
		return nil, errors.New("not found")
	}
	video, err := dbc.Queries(ctx).GetVideoByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("not found")
		}
		return nil, err
	}
	if video == nil {
		return nil, errors.New("not found")
	}
	path := ""
	if video.VideoPath != nil {
		path = strings.TrimSpace(*video.VideoPath)
	}
	files := ingest.DerivedAssetFiles(path, uuidString(video.ID))
	jobs, err := dbc.Queries(ctx).ListIngestJobsForVideo(ctx, id)
	if err != nil {
		return nil, err
	}
	partial := false
	probe, probeOK := assetProbe(video.ProbeData)
	if !probeOK {
		partial = true
		probe["detail"] = "probe data is not stored yet"
	}
	faststart, known := ingest.FaststartKnown(path)
	if known {
		probe["faststart"] = faststart
	} else {
		partial = true
		probe["faststart"] = nil
		if path != "" {
			probe["faststart_detail"] = "normalize in progress or the file could not be read"
		}
	}
	priorities := runtimecfg.PriorityCreatorIDs(ctx)
	positions := map[string]int32{}
	assets := map[string]any{}
	for name, file := range files {
		item := map[string]any{
			"status":         file.Status,
			"queued_at":      nil,
			"queue_position": nil,
			"updated_at":     nil,
			"last_error":     nil,
		}
		if file.Detail != "" {
			item["detail"] = file.Detail
		}
		if job := coveringAssetJob(jobs, name); job != nil {
			item["job_id"] = uuidString(job.ID)
			item["queued_at"] = timestamptz(job.CreatedAt)
			item["updated_at"] = timestamptz(job.UpdatedAt)
			if job.LastError != nil && strings.TrimSpace(*job.LastError) != "" {
				item["last_error"] = *job.LastError
			}
			switch string(job.Status) {
			case "processing":
				if file.Status != "ready" && file.Status != "source" {
					item["status"] = "processing"
				}
			case "queued":
				if file.Status != "ready" && file.Status != "source" {
					item["status"] = "queued"
					pos, ok := positions[uuidString(job.ID)]
					if !ok {
						ahead, countErr := dbc.Queries(ctx).CountAssetJobsAhead(ctx, &db.CountAssetJobsAheadParams{
							PriorityCreatorIds: priorities,
							ID:                 job.ID,
						})
						if countErr != nil {
							return nil, countErr
						}
						pos = ahead + 1
						positions[uuidString(job.ID)] = pos
					}
					item["queue_position"] = pos
				}
			case "failed":
				if file.Status != "ready" && file.Status != "source" {
					item["status"] = "failed"
				}
			}
		}
		assets[name] = item
	}
	var duration any
	if video.DurationSeconds != nil && *video.DurationSeconds > 0 {
		duration = *video.DurationSeconds
	} else {
		partial = true
	}
	return map[string]any{
		"video_id":         uuidString(video.ID),
		"partial":          partial,
		"duration_seconds": duration,
		"video_path":       path,
		"probe":            probe,
		"assets":           assets,
	}, nil
}

func assetProbe(info *videoinfo.ProbeInfo) (map[string]any, bool) {
	out := map[string]any{
		"container":   nil,
		"video_codec": nil,
		"audio_codec": nil,
	}
	if info == nil {
		return out, false
	}
	if name := strings.TrimSpace(info.Format.FormatName); name != "" {
		out["container"] = name
	}
	for _, stream := range info.Streams {
		switch stream.CodecType {
		case "video":
			if out["video_codec"] == nil && strings.TrimSpace(stream.CodecName) != "" {
				out["video_codec"] = stream.CodecName
			}
		case "audio":
			if out["audio_codec"] == nil && strings.TrimSpace(stream.CodecName) != "" {
				out["audio_codec"] = stream.CodecName
			}
		}
	}
	return out, out["container"] != nil || out["video_codec"] != nil || out["audio_codec"] != nil
}

func coveringAssetJob(jobs []*db.ListIngestJobsForVideoRow, asset string) *db.ListIngestJobsForVideoRow {
	var matched *db.ListIngestJobsForVideoRow
	for _, job := range jobs {
		if job == nil || !assetPoolJob(job) || !jobCoversAsset(job.AssetScope, asset) {
			continue
		}
		if matched == nil {
			matched = job
		}
		switch string(job.Status) {
		case "queued", "processing":
			return job
		}
	}
	return matched
}

func assetPoolJob(job *db.ListIngestJobsForVideoRow) bool {
	if job.AssetScope != nil && strings.TrimSpace(*job.AssetScope) != "" {
		return true
	}
	spoolEmpty := job.SpoolDir == nil || strings.TrimSpace(*job.SpoolDir) == ""
	infoEmpty := job.InfoJsonPath == nil || strings.TrimSpace(*job.InfoJsonPath) == ""
	return spoolEmpty && infoEmpty
}

func jobCoversAsset(scope *string, asset string) bool {
	if scope == nil {
		return true
	}
	s := strings.TrimSpace(*scope)
	return s == "" || s == "all" || s == asset
}

func timestamptz(t pgtype.Timestamptz) any {
	if !t.Valid {
		return nil
	}
	return t.Time.UTC().Format(time.RFC3339)
}
