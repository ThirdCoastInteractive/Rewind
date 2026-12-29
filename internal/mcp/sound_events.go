package mcp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/jsnum"
)

const soundEventNote = "Events are detector labels, not proof of a joke or a song."

func registerSoundEventTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_sound_events",
		Description: "List sound events for one video. " + soundEventNote + " When end is greater than start, keep events that overlap that range; otherwise return every event from the latest set. kinds may be laughter, applause, or music; empty kinds returns all. If there is no succeeded set, events is empty and status is the set status or missing. Read-only.",
	}, getSoundEvents(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "enqueue_sound_events",
		Description: "Queue sound-event detection for one archived video, the same job the archive enqueues for a new file. " + soundEventNote + " Returns queued true when a job is submitted, or already_present when this file already has a succeeded set for the current detector config. Requires mcp:write. dry_run checks the same preconditions and does not write.",
	}, enqueueSoundEvents(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_audio_events",
		Description: "List audio events for one video. label filters to one detector label such as laughter or applause. Empty label returns every label. " + soundEventNote + " Same rows as get_sound_events. Read-only.",
	}, getAudioEvents(dbc))
}

type audioEventArgs struct {
	VideoID string `json:"video_id" jsonschema:"Video UUID"`
	Label   string `json:"label,omitempty" jsonschema:"Optional detector label: laughter, applause, or music."`
}

func getAudioEvents(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *audioEventArgs) (*mcpsdk.CallToolResult, any, error) {
	read := getSoundEvents(dbc)
	return func(ctx context.Context, req *mcpsdk.CallToolRequest, args *audioEventArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		kinds := []string{}
		if label := strings.TrimSpace(args.Label); label != "" {
			kinds = []string{label}
		}
		return read(ctx, req, &soundEventArgs{VideoID: args.VideoID, Kinds: kinds})
	}
}

type soundEventArgs struct {
	VideoID string   `json:"video_id" jsonschema:"Video UUID"`
	Start   jsnum.F  `json:"start,omitempty" jsonschema:"Range start in seconds. Used only when end is greater than start."`
	End     jsnum.F  `json:"end,omitempty" jsonschema:"Range end in seconds. Used only when greater than start."`
	Kinds   []string `json:"kinds,omitempty" jsonschema:"Optional detector labels: laughter, applause, music. Empty returns every label."`
}

type soundEventView struct {
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
	Kind      string  `json:"kind"`
	ScorePeak float64 `json:"score_peak"`
	ScoreMean float64 `json:"score_mean"`
}

type soundEventResult struct {
	Status string           `json:"status"`
	Events []soundEventView `json:"events"`
}

func getSoundEvents(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *soundEventArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *soundEventArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireSoundEventDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if err = requireWorkspaceVideo(ctx, q, id); err != nil {
			return nil, nil, err
		}
		set, err := q.GetLatestAudioEventSet(ctx, id)
		if isNoRows(err) {
			set, err = nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		var rows []*db.ListMediaEventsForSetRow
		if set != nil && set.Status == "succeeded" {
			rows, err = q.ListMediaEventsForSet(ctx, set.ID)
			if err != nil {
				return nil, nil, err
			}
		} else if set == nil {
			if _, videoErr := q.GetVideoByID(ctx, id); videoErr != nil {
				if isNoRows(videoErr) {
					return nil, nil, fmt.Errorf("video not found")
				}
				return nil, nil, videoErr
			}
		}
		result, err := buildSoundEventResult(set, rows, float64(args.Start), float64(args.End), args.Kinds)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"video_id": uuidString(id),
			"status":   result.Status,
			"events":   result.Events,
		})
	}
}

func enqueueSoundEvents(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *enqueueMediaArgs) (*mcpsdk.CallToolResult, any, error) {
	return runEnqueueSoundEvents(dbc, nil, nil, nil)
}

func runEnqueueSoundEvents(dbc *db.DatabaseConnection, video func(context.Context, *db.Queries, pgtype.UUID) (*db.Video, error), present func(context.Context, *db.Queries, pgtype.UUID, string, string) (bool, error), enqueue func(context.Context, *db.Queries, pgtype.UUID, string, string) error) func(context.Context, *mcpsdk.CallToolRequest, *enqueueMediaArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *enqueueMediaArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireSoundEventDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if err = requireWorkspaceVideo(ctx, q, id); err != nil {
			return nil, nil, err
		}
		if video == nil {
			video = func(ctx context.Context, q *db.Queries, id pgtype.UUID) (*db.Video, error) {
				return q.GetVideoByID(ctx, id)
			}
		}
		if present == nil {
			present = soundEventsAlreadyPresent
		}
		if enqueue == nil {
			enqueue = audioevents.EnqueueForFile
		}
		loaded, err := video(ctx, q, id)
		if err != nil {
			if isNoRows(err) {
				return nil, nil, fmt.Errorf("video not found")
			}
			return nil, nil, err
		}
		if loaded == nil {
			return nil, nil, fmt.Errorf("video not found")
		}
		path := ""
		if loaded.VideoPath != nil {
			path = strings.TrimSpace(*loaded.VideoPath)
		}
		if path == "" {
			return nil, nil, fmt.Errorf("waiting_assets: no video file")
		}
		if !audioevents.Enabled(ctx) {
			return nil, nil, fmt.Errorf("sound event detection is turned off")
		}
		if err := audioevents.CheckReady(ctx); err != nil {
			return nil, nil, err
		}
		digest := strings.TrimSpace(audioevents.Digest(ctx))
		already, err := present(ctx, q, id, path, digest)
		if err != nil {
			return nil, nil, err
		}
		if digest == "" {
			return nil, nil, fmt.Errorf("sound event model is not available")
		}
		if args.DryRun {
			if !already {
				if err = requireMLPlugin(false); err != nil {
					return nil, nil, err
				}
			}
			return jsonResult(dryRunBody(wouldEnqueue, map[string]any{
				"video_id":        uuidString(id),
				"kind":            "audio_events",
				"already_present": already,
			}))
		}
		if err = enqueue(ctx, q, id, path, digest); err != nil {
			return nil, nil, err
		}
		return jsonResult(analysisEnqueueResult(uuidString(id), already))
	}
}

func requireSoundEventDB(dbc *db.DatabaseConnection) error {
	if dbc == nil || dbc.Pool == nil {
		return fmt.Errorf("database unavailable")
	}
	return nil
}

func isNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows)
}

func buildSoundEventResult(set *db.GetLatestAudioEventSetRow, rows []*db.ListMediaEventsForSetRow, start, end float64, kinds []string) (soundEventResult, error) {
	allowed, err := normalizeSoundKinds(kinds)
	if err != nil {
		return soundEventResult{}, err
	}
	status := "missing"
	if set != nil {
		status = strings.TrimSpace(set.Status)
		if status == "" {
			status = "missing"
		}
	}
	if status != "succeeded" {
		return soundEventResult{Status: status, Events: []soundEventView{}}, nil
	}
	return soundEventResult{Status: status, Events: filterSoundEvents(rows, start, end, allowed)}, nil
}

func normalizeSoundKinds(kinds []string) (map[string]struct{}, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	allowed := make(map[string]struct{}, len(kinds))
	for _, kind := range kinds {
		k := strings.ToLower(strings.TrimSpace(kind))
		if k == "" {
			continue
		}
		switch k {
		case "laughter", "applause", "music":
			allowed[k] = struct{}{}
		default:
			return nil, fmt.Errorf("kind must be laughter, applause, or music")
		}
	}
	if len(allowed) == 0 {
		return nil, nil
	}
	return allowed, nil
}

func filterSoundEvents(rows []*db.ListMediaEventsForSetRow, start, end float64, allowed map[string]struct{}) []soundEventView {
	events := make([]soundEventView, 0)
	ranged := end > start
	for _, row := range rows {
		if row == nil {
			continue
		}
		if ranged && (row.StartTs >= end || row.EndTs <= start) {
			continue
		}
		kind := strings.TrimSpace(row.Kind)
		if allowed != nil {
			if _, ok := allowed[strings.ToLower(kind)]; !ok {
				continue
			}
		}
		events = append(events, soundEventView{
			Start:     row.StartTs,
			End:       row.EndTs,
			Kind:      kind,
			ScorePeak: row.ScorePeak,
			ScoreMean: row.ScoreMean,
		})
	}
	return events
}

// soundEventsAlreadyPresent reports the same succeeded-set match EnqueueForFile uses.
func soundEventsAlreadyPresent(ctx context.Context, q *db.Queries, videoID pgtype.UUID, path, digest string) (bool, error) {
	digest = strings.TrimSpace(digest)
	path = strings.TrimSpace(path)
	if q == nil || digest == "" || path == "" {
		return false, nil
	}
	fingerprint, err := audioevents.FingerprintFile(path)
	if err != nil {
		return false, fmt.Errorf("media source fingerprint: %w", err)
	}
	return q.AudioEventSetSucceeded(ctx, &db.AudioEventSetSucceededParams{
		VideoID:           videoID,
		SourceFingerprint: fingerprint,
		ModelDigest:       digest,
		ConfigHash:        audioevents.ConfigHash(),
	})
}

func analysisEnqueueResult(videoID string, alreadyPresent bool) map[string]any {
	return map[string]any{
		"video_id":        videoID,
		"queued":          !alreadyPresent,
		"already_present": alreadyPresent,
	}
}
