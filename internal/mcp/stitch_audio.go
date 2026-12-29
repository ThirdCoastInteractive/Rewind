package mcp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/encode"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/storage"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

type stitchAudioPreviewArgs struct {
	ProjectID string `json:"project_id" jsonschema:"Owned Stitch project UUID."`
	Revision  *int64 `json:"revision" jsonschema:"Explicit project revision to render."`
	StartUS   int64  `json:"start_us" jsonschema:"Range start in microseconds. The range may be at most 4 seconds."`
	EndUS     int64  `json:"end_us" jsonschema:"Range end in microseconds. The range may be at most 4 seconds."`
}

type stitchMixMeterArgs struct {
	ProjectID string `json:"project_id" jsonschema:"Owned Stitch project UUID."`
	StartUS   *int64 `json:"start_us,omitempty" jsonschema:"Range start in microseconds. Omit with end_us to measure from the start."`
	EndUS     *int64 `json:"end_us,omitempty" jsonschema:"Range end in microseconds. The range may be at most 120 seconds."`
}

func registerStitchAudioTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "stitch_audio_preview",
		Description: "Render a mixed WAV of an owned stitch range and return a signed asset_url. The range is at most 4 seconds and uses the same mix as export, including tracks, sidechain ducking, and the master loudnorm. No render job is stored. The URL expires within one hour. Requires mcp:write.",
	}, stitchAudioPreviewMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "stitch_mix_meter",
		Description: "Measure integrated LUFS, short-term LUFS, loudness range, and true peak for an owned stitch range. Per-track numbers are ebur128 on each source range with static clip, track, and project gain. Curves and sidechain ducking are not in those numbers. The full mix is measured only for a range of at most 4 seconds, and that measurement includes curves, ducking, and the master loudnorm. At most 16 sources and 120 seconds are measured. These are LUFS and dBTP, not waveform dBFS. Requires mcp:read.",
	}, stitchMixMeterMCP(dbc))
}

func stitchAudioPreviewMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchAudioPreviewArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *stitchAudioPreviewArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			return nil, nil, fmt.Errorf("preview arguments are required")
		}
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		out, cacheID, err := renderAudioSample(ctx, dbc, tokenFrom(ctx).UserID, in)
		if err != nil {
			return nil, nil, err
		}
		link, err := SignStitchFrameURL(cacheID, time.Now())
		if err != nil {
			return nil, nil, err
		}
		out["asset_url"] = link
		return jsonResult(out)
	}
}
func renderAudioSample(ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, in *stitchAudioPreviewArgs) (map[string]any, string, error) {
	if in.Revision == nil || *in.Revision < 0 || in.StartUS < 0 || in.EndUS <= in.StartUS || in.EndUS-in.StartUS > 4_000_000 {
		return nil, "", fmt.Errorf("project_id, revision, and a preview range of at most 4 seconds are required")
	}
	projectID, err := uuid.Parse(in.ProjectID)
	if err != nil {
		return nil, "", fmt.Errorf("invalid project_id")
	}

	project := pgtype.UUID{Bytes: projectID, Valid: true}
	store := stitch.NewStore(dbc)
	current, err := store.Get(ctx, owner, project)
	if err != nil {
		return nil, "", err
	}
	frameTime := in.StartUS + (in.EndUS-in.StartUS)/2
	options := stitch.ProxyRenderOptions(frameTime, stitch.ResolveCaptionMode("", current.Document.Settings.CaptionMode), false, nil)
	snapshot, err := store.FrameSnapshot(ctx, owner, project, *in.Revision, options)
	if err != nil {
		return nil, "", err
	}
	exports := stringsTrimExports()
	mp4, err := encode.RenderCanonicalProxy(ctx, dbc.Queries(ctx), exports, storage.MediaRoot(), snapshot, frameTime, in.EndUS-in.StartUS)
	if err != nil {
		return nil, "", fmt.Errorf("project %s audio preview failed: %w", projectID, err)
	}
	wav, measured, measureErr := wavAndLoudness(ctx, mp4)
	if len(wav) == 0 {
		if measureErr == nil {
			measureErr = fmt.Errorf("audio preview was empty")
		}
		return nil, "", measureErr
	}
	cacheID, err := stitch.CacheAudioPreview(wav)
	if err != nil {
		return nil, "", err
	}
	out := map[string]any{
		"project_id": projectID.String(),
		"revision":   *in.Revision,
		"start_us":   in.StartUS,
		"end_us":     in.EndUS,
		"mime":       "audio/wav",

		"size_bytes":        len(wav),
		"cache_ttl_seconds": int64(time.Hour.Seconds()),
	}
	if measureErr != nil {
		out["measure_error"] = measureErr.Error()
	} else {
		out["integrated_lufs"] = measured.IntegratedLUFS
		out["loudness_range"] = measured.LoudnessRange
		out["true_peak_db"] = measured.TruePeakDB
		out["short_term_max_lufs"] = measured.ShortTermMax
	}
	if snapshot.Timeline.WordTimingNote != "" {
		out["censor_timing"] = "unchecked"
		out["warning"] = snapshot.Timeline.WordTimingNote + " Transcribe the recording or repair word timings before export."
	}
	return out, cacheID, nil
}

func stitchMixMeterMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchMixMeterArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *stitchMixMeterArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			return nil, nil, fmt.Errorf("meter arguments are required")
		}
		token := tokenFrom(ctx)
		if token == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		projectID, err := uuid.Parse(in.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		project := pgtype.UUID{Bytes: projectID, Valid: true}
		current, err := stitch.NewStore(dbc).Get(ctx, token.UserID, project)
		if err != nil {
			return nil, nil, err
		}
		start, end, err := meterRange(current.Document, in.StartUS, in.EndUS)
		if err != nil {
			return nil, nil, err
		}
		items := meterSources(current.Document, start, end)
		truncated := len(items) > 16
		if truncated {
			items = items[:16]
		}
		measured := make([]map[string]any, 0, len(items))
		for _, item := range items {
			row := map[string]any{
				"id": item.id, "kind": item.kind, "name": item.name,
				"start_us": item.timeline, "duration_us": item.duration, "gain_db": item.gain,
			}
			path, cleanup, pathErr := encode.TrackSourceFile(ctx, dbc.Queries(ctx), storage.MediaRoot(), item.videoID)
			if cleanup != nil {
				defer cleanup()
			}
			if pathErr != nil {
				row["error"] = pathErr.Error()
				measured = append(measured, row)
				continue
			}
			summary, measureErr := ffmpeg.MeasureFileLoudness(ctx, path, time.Duration(item.sourceIn)*time.Microsecond, time.Duration(item.duration)*time.Microsecond, item.gain)
			if measureErr != nil {
				row["error"] = measureErr.Error()
			} else {
				putLoudness(row, summary)
			}
			measured = append(measured, row)
		}
		out := map[string]any{
			"project_id": projectID.String(),
			"start_us":   start,
			"end_us":     end,
			"tracks":     measured,
			"truncated":  truncated,
			"note":       "Per-track loudness uses static gain. Curves and sidechain ducking are included only in mix.",
		}
		if end-start <= 4_000_000 {
			mix, mixErr := measureMix(ctx, dbc, token.UserID, project, current, start, end)
			if mixErr != nil {
				out["mix_error"] = mixErr.Error()
			} else {
				out["mix"] = mix
			}
		} else {
			out["mix_error"] = "full mix loudness requires a range of at most 4 seconds"
		}
		return jsonResult(out)
	}
}

type meterSource struct {
	id       string
	kind     string
	name     string
	videoID  string
	timeline int64
	sourceIn int64
	duration int64
	gain     float64
}

func meterRange(doc stitch.Document, start, end *int64) (int64, int64, error) {
	if (start == nil) != (end == nil) {
		return 0, 0, fmt.Errorf("start_us and end_us must be provided together")
	}
	from, to := int64(0), stitch.DocumentEndUS(doc)
	if start != nil {
		from, to = *start, *end
	}
	if from < 0 || to <= from {
		return 0, 0, fmt.Errorf("invalid meter range")
	}
	if to-from > 120_000_000 {
		return 0, 0, fmt.Errorf("meter range must be at most 120 seconds")
	}
	return from, to, nil
}

func meterSources(doc stitch.Document, start, end int64) []meterSource {
	var items []meterSource
	for _, seg := range doc.Segments {
		if seg.VideoID == "" || (seg.Type != "" && seg.Type != "clip" && seg.Type != "video" && seg.Type != "stitch") {
			continue
		}
		soundStart := seg.SoundTimelineStartUS()
		soundDur := seg.SoundOutUS() - seg.SoundInUS()
		extra, length, ok := overlapUS(soundStart, soundDur, start, end)
		if !ok {
			continue
		}
		items = append(items, meterSource{
			id: seg.ID, kind: "segment", name: seg.Text, videoID: seg.VideoID,
			timeline: soundStart + extra, sourceIn: seg.SoundInUS() + extra, duration: length,
			gain: seg.GainDB + doc.Settings.AudioGain,
		})
	}
	for i, track := range doc.Tracks {
		if !stitch.TrackHeard(doc.Tracks, i) {
			continue
		}
		for _, clip := range track.Clips {
			extra, length, ok := overlapUS(clip.StartUS, clip.DurationUS, start, end)
			if !ok {
				continue
			}
			items = append(items, meterSource{
				id: clip.ID, kind: track.Kind, name: track.Name, videoID: clip.VideoID,
				timeline: clip.StartUS + extra, sourceIn: clip.SourceInUS + extra, duration: length,
				gain: clip.GainDB + track.GainDB + doc.Settings.AudioGain,
			})
		}
	}
	return items
}

func overlapUS(start, duration, rangeStart, rangeEnd int64) (extra, length int64, ok bool) {
	if duration <= 0 {
		return 0, 0, false
	}
	from := start
	if rangeStart > from {
		from = rangeStart
	}
	to := start + duration
	if rangeEnd < to {
		to = rangeEnd
	}
	if to <= from {
		return 0, 0, false
	}
	return from - start, to - from, true
}

func measureMix(ctx context.Context, dbc *db.DatabaseConnection, owner, project pgtype.UUID, current stitch.Snapshot, start, end int64) (map[string]any, error) {
	frameTime := start + (end-start)/2
	options := stitch.ProxyRenderOptions(frameTime, stitch.ResolveCaptionMode("", current.Document.Settings.CaptionMode), false, nil)
	snapshot, err := stitch.NewStore(dbc).FrameSnapshot(ctx, owner, project, current.Revision, options)
	if err != nil {
		return nil, err
	}
	mp4, err := encode.RenderCanonicalProxy(ctx, dbc.Queries(ctx), stringsTrimExports(), storage.MediaRoot(), snapshot, frameTime, end-start)
	if err != nil {
		return nil, err
	}
	_, summary, err := wavAndLoudness(ctx, mp4)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	putLoudness(out, summary)
	return out, nil
}

func putLoudness(row map[string]any, summary ffmpeg.LoudnessSummary) {
	row["integrated_lufs"] = summary.IntegratedLUFS
	row["loudness_range"] = summary.LoudnessRange
	row["true_peak_db"] = summary.TruePeakDB
	row["short_term_max_lufs"] = summary.ShortTermMax
	row["short_term_lufs"] = thinFloats(summary.ShortTermLUFS, 120)
}

func thinFloats(values []float64, max int) []float64 {
	if len(values) <= max {
		return values
	}
	out := make([]float64, max)
	for i := range out {
		out[i] = values[i*len(values)/max]
	}
	return out
}

func wavAndLoudness(ctx context.Context, mp4 []byte) ([]byte, ffmpeg.LoudnessSummary, error) {
	dir, err := os.MkdirTemp("", "stitch-audio-")
	if err != nil {
		return nil, ffmpeg.LoudnessSummary{}, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "preview.mp4")
	out := filepath.Join(dir, "preview.wav")
	if err := os.WriteFile(in, mp4, 0o600); err != nil {
		return nil, ffmpeg.LoudnessSummary{}, err
	}
	if err := ffmpeg.RunArgs(ctx, []string{"-hide_banner", "-y", "-i", in, "-vn", "-acodec", "pcm_s16le", "-ar", "48000", "-ac", "2", out}); err != nil {
		return nil, ffmpeg.LoudnessSummary{}, fmt.Errorf("extract preview audio: %w", err)
	}
	wav, err := os.ReadFile(out)
	if err != nil {
		return nil, ffmpeg.LoudnessSummary{}, err
	}
	summary, measureErr := ffmpeg.MeasureFileLoudness(ctx, out, 0, 0, 0)
	return wav, summary, measureErr
}

func stringsTrimExports() string {
	exports := os.Getenv("EXPORTS_DIR")
	if exports == "" {
		return "/exports"
	}
	return exports
}
