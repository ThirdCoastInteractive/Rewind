package mcp

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

type analyzeAudioArgs struct {
	VideoID          string `json:"video_id" jsonschema:"Video whose waveform peaks are analyzed."`
	SourceInUS       int64  `json:"source_in_us,omitempty" jsonschema:"Source window start in microseconds. 0 is the start of the file."`
	DurationUS       int64  `json:"duration_us,omitempty" jsonschema:"Source window length in microseconds. 0 uses the rest of the waveform."`
	OriginUS         int64  `json:"origin_us,omitempty" jsonschema:"Project-timeline time where source_in_us lands."`
	ProjectID        string `json:"project_id,omitempty" jsonschema:"Owned stitch project. Required when store is true."`
	TrackID          string `json:"track_id,omitempty" jsonschema:"When storing, replace markers for this lane only. Empty replaces every audio marker."`
	Store            bool   `json:"store,omitempty" jsonschema:"Write the detected markers with set_audio_markers."`
	ExpectedRevision *int64 `json:"expected_revision,omitempty" jsonschema:"Required when store is true."`
	OperationKey     string `json:"operation_key,omitempty" jsonschema:"Required when store is true."`
}

func registerAudioMarkerTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "analyze_audio_markers",
		Description: "Detect beats, downbeats, onset hits, and approximate loudness from stored waveform peaks. Downbeats are every fourth detected beat, not a transcribed bar. Loudness values are dBFS, not LUFS. Song sections, vocal, drum, bass, and other stems, and kick versus snare are unavailable. store writes the markers onto an owned stitch project with set_audio_markers. Requires mcp:read, and mcp:write when store is true.",
	}, analyzeAudioMarkersMCP(dbc))
}

func analyzeAudioMarkersMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *analyzeAudioArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *analyzeAudioArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		videoID, err := canonicalVideoID(in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if in.Store {
			if err := requireWrite(ctx); err != nil {
				return nil, nil, err
			}
			if in.ExpectedRevision == nil || in.OperationKey == "" || in.ProjectID == "" {
				return nil, nil, fmt.Errorf("project_id, expected_revision, and operation_key are required when store is true")
			}
		}
		peaks, bucket, err := loadWaveform(videoID)
		if err != nil {
			return nil, nil, err
		}
		window := sliceWaveform(peaks, bucket, in.SourceInUS, in.DurationUS)
		bpm, markers := stitch.DetectBeatMarkers(window, bucket, in.OriginUS)
		out := map[string]any{
			"video_id":    videoID,
			"bpm":         bpm,
			"origin_us":   in.OriginUS,
			"markers":     markers,
			"unavailable": []string{"song sections", "vocal stem", "drum stem", "bass stem", "other stem", "kick versus snare"},
			"note":        "Downbeats are every fourth detected beat. Loudness values are dBFS, not LUFS.",
		}
		if !in.Store {
			return jsonResult(out)
		}
		if len(markers) == 0 {
			return nil, nil, fmt.Errorf("no audio markers were detected")
		}
		token := tokenFrom(ctx)
		if token == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		projectID, err := uuid.Parse(in.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		actor := ActorFrom(ctx)
		result, err := stitch.NewStore(dbc).Commit(ctx, token.UserID, pgtype.UUID{Bytes: projectID, Valid: true}, *in.ExpectedRevision, in.OperationKey, stitch.Actor{Kind: string(actor.Kind), ID: actor.ID, Name: actor.ClientName}, "Store detected audio markers", []stitch.Operation{{
			Type:    "set_audio_markers",
			TrackID: in.TrackID,
			Markers: markers,
		}})
		if err != nil {
			return nil, nil, err
		}
		out["project_id"] = projectID.String()
		out["revision"] = result.Revision
		return jsonResult(out)
	}
}

func sliceWaveform(peaks []int16, bucket float64, sourceInUS, durationUS int64) []int16 {
	if bucket <= 0 || len(peaks) == 0 {
		return nil
	}
	start := int(float64(sourceInUS) / 1e6 / bucket)
	if start < 0 {
		start = 0
	}
	if start >= len(peaks) {
		return nil
	}
	end := len(peaks)
	if durationUS > 0 {
		count := int(float64(durationUS) / 1e6 / bucket)
		if count < 1 {
			count = 1
		}
		if start+count < end {
			end = start + count
		}
	}
	return peaks[start:end]
}
