package encode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

const maxCanonicalFramePNG = int64(32 * 1024 * 1024)

var canonicalFrameSlots = make(chan struct{}, 2)

// RenderCanonicalFrame renders a PNG directly from an immutable snapshot at
// frameTimeUS. Nested stitch sources are resolved through q and exportsDir.
func RenderCanonicalFrame(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, snapshot stitch.RenderSnapshot, frameTimeUS int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	select {
	case canonicalFrameSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-canonicalFrameSlots }()

	startUS, endUS, frameUS, err := canonicalFrameWindow(snapshot, frameTimeUS)
	if err != nil {
		return nil, err
	}
	snapshot.Document.Overlays = stitch.ClockTextOverlays(snapshot.Document.Overlays, snapshot.Timeline.OverlayClocks, frameUS, frameUS+1)
	_, _, err = sliceCanonicalWindow(&snapshot, startUS, endUS)
	if err != nil {
		return nil, err
	}
	snapshot.Options.Scope = "range"
	snapshot.Options.StartUS, snapshot.Options.EndUS = startUS, endUS
	snapshot.Options.FrameTimeUS = frameUS
	localFrameUS := frameUS - startUS

	segments, err := canonicalLegacySegments(snapshot)
	if err != nil {
		return nil, err
	}
	segmentJSON, err := json.Marshal(segments)
	if err != nil {
		return nil, err
	}
	globalFilters, err := stitch.AppendPictureFilters(snapshot.Document.Settings.Filter, nil)
	if err != nil {
		return nil, err
	}
	if len(globalFilters) == 0 || string(globalFilters) == "null" {
		globalFilters = []byte("[]")
	}

	job := &db.FindAndLockPendingStitchJobRow{ID: pgtype.UUID{}, Title: "canonical frame", Format: "mp4", Quality: "high", Segments: segmentJSON, GlobalFilters: globalFilters, RenderKind: "frame"}
	job.DocumentSnapshot, err = json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	job.RenderOptions, err = json.Marshal(snapshot.Options)
	if err != nil {
		return nil, err
	}
	var assets []*os.File
	defer func() {
		for _, f := range assets {
			closeRenderAsset(f)
		}
	}()
	fontsDir, err := snapshotRenderFontsDir(snapshot,
		snapshot.Options.CaptionMode == "burn" && len(snapshot.Document.Captions) > 0 || hasVisibleVectorOverlayAt(snapshot.Document.Overlays, localFrameUS))
	if err != nil {
		return nil, err
	}
	if fontsDir != "" {
		defer os.RemoveAll(fontsDir)
	}
	if snapshot.Options.CaptionMode == "burn" && len(snapshot.Document.Captions) > 0 {
		doc := snapshot.Document
		wordHighlight := snapshot.Options.WordHighlight
		doc, wordHighlight = applyCanonicalWordHighlight(doc, snapshot.Options)
		if snapshot.Options.Censor != nil {
			doc = maskCaptionDocument(doc, *snapshot.Options.Censor)
		}
		content, err := CompileCanonicalCaptions(doc, "ass", wordHighlight)
		if err != nil {
			return nil, err
		}
		captionFile, captionPath, err := newAnonymousRenderAsset("rewind-canonical-captions", []byte(content), 3+len(assets))
		if err != nil {
			return nil, err
		}
		assets = append(assets, captionFile)
		var filters []ffmpeg.FilterSpec
		if err := json.Unmarshal(job.GlobalFilters, &filters); err != nil {
			return nil, fmt.Errorf("invalid document filters: %w", err)
		}
		assPath := escapeFFmpegFilterPath(captionPath)
		filters = append(filters, ffmpeg.FilterSpec{Type: "ass", Params: map[string]any{
			"filename": assPath,
			"fontsdir": escapeFFmpegFilterPath(fontsDir),
		}})
		job.GlobalFilters, _ = json.Marshal(filters)
	}
	var data []byte
	if err := processStitchBodyWithFrame(ctx, q, exportsDir, downloadsDir, job, nil, false, &directFrameOutput{Path: "pipe:1", At: time.Duration(localFrameUS) * time.Microsecond, Data: &data, ExtraFiles: assets}); err != nil {
		return nil, err
	}
	if err := applyCanonicalFrameOverlays(ctx, &data, snapshot, localFrameUS, fontsDir); err != nil {
		return nil, err
	}
	if int64(len(data)) > maxCanonicalFramePNG {
		return nil, fmt.Errorf("rendered frame exceeds %d-byte PNG limit", maxCanonicalFramePNG)
	}
	if len(data) < 8 || string(data[:8]) != "\x89PNG\r\n\x1a\n" {
		return nil, fmt.Errorf("frame renderer returned invalid PNG data")
	}
	return data, nil
}

func snapshotRenderFontsDir(snapshot stitch.RenderSnapshot, needed bool) (string, error) {
	if !needed || len(snapshot.Fonts) == 0 {
		return "", nil
	}
	return writeSnapshotFonts(snapshot.Fonts)
}

func hasVisibleVectorOverlayAt(overlays []stitch.Overlay, atUS int64) bool {
	for _, overlay := range overlays {
		if overlay.Visible && overlay.StartUS <= atUS && atUS < overlay.EndUS && canonicalOverlayClass(overlay) == "vector" {
			return true
		}
	}
	return false
}

func escapeFFmpegFilterPath(path string) string {
	path = strings.ReplaceAll(filepath.ToSlash(path), ":", `\:`)
	return strings.ReplaceAll(path, "'", `\'`)
}

func applyCanonicalFrameOverlays(ctx context.Context, png *[]byte, snapshot stitch.RenderSnapshot, atUS int64, fontsDir string) error {
	assets, err := verifiedOverlayAssets(snapshot)
	if err != nil {
		return err
	}
	var overlays []stitch.Overlay
	for _, overlay := range snapshot.Document.Overlays {
		if overlay.Visible && overlay.StartUS <= atUS && atUS < overlay.EndUS {
			overlay = windowOverlay(overlay, atUS, atUS+1)
			overlay.EndUS = 1_000_000
			overlays = append(overlays, overlay)
		}
	}
	if len(overlays) == 0 {
		return nil
	}
	sort.SliceStable(overlays, func(i, j int) bool { return overlays[i].Z < overlays[j].Z })
	for _, overlay := range overlays {
		var args []string
		var extra []*os.File
		var inputFiles []string
		switch canonicalOverlayClass(overlay) {
		case "effect":
			graph, err := RegionEffectGraph("0:v", []stitch.Overlay{overlay}, snapshot.Document.Width, snapshot.Document.Height)
			if err != nil {
				return err
			}
			inputFiles = []string{"-filter_complex", graph, "-map", "[v]"}
		case "image":
			asset, ok := assets[overlay.AssetID]
			if !ok {
				return fmt.Errorf("overlay %q asset %q is missing", overlay.ID, overlay.AssetID)
			}
			inputFiles = []string{"-loop", "1", "-i", asset.Path, "-filter_complex", imageOverlayGraph(overlay), "-map", "[v]"}
		default:
			ass, err := CompileCanonicalOverlays(stitch.Document{Width: snapshot.Document.Width, Height: snapshot.Document.Height, Overlays: []stitch.Overlay{overlay}})
			if err != nil {
				return err
			}
			assFile, assPath, err := newAnonymousRenderAsset("rewind-canonical-overlay", []byte(ass), 3)
			if err != nil {
				return err
			}
			extra = append(extra, assFile)
			filter := "ass=filename='" + escapeFFmpegFilterPath(assPath) + "':fontsdir='" + escapeFFmpegFilterPath(fontsDir) + "'"
			inputFiles = []string{"-vf", filter}
		}
		args = append([]string{"-nostdin", "-hide_banner", "-loglevel", "error", "-f", "image2pipe", "-vcodec", "png", "-i", "pipe:0"}, inputFiles...)
		args = append(args, "-frames:v", "1", "-an", "-f", "image2pipe", "-vcodec", "png", "pipe:1")
		data, err := runFFmpegOutputEnv(ctx, args, bytes.NewReader(*png), extra, maxCanonicalFramePNG, nil)
		for _, f := range extra {
			closeRenderAsset(f)
		}
		if err != nil {
			return fmt.Errorf("overlay %q: %w", overlay.ID, err)
		}
		*png = data
	}
	return nil
}

func processCanonicalFrame(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, job *db.FindAndLockPendingStitchJobRow) error {
	var snap stitch.RenderSnapshot
	if err := json.Unmarshal(job.DocumentSnapshot, &snap); err != nil {
		return fmt.Errorf("invalid canonical frame snapshot: %w", err)
	}
	timeUS := snap.Options.FrameTimeUS
	if timeUS <= 0 && job.FrameTimeUs != nil {
		timeUS = *job.FrameTimeUs
	}
	if timeUS < 0 {
		return fmt.Errorf("invalid frame timestamp")
	}
	data, err := RenderCanonicalFrame(ctx, q, exportsDir, downloadsDir, snap, timeUS)
	if err != nil {
		if isStitchCancel(err) || stitchJobCancelled(ctx, q, job.ID) {
			return errStitchCancelled
		}
		return err
	}
	if err := cancelledStitchResult(ctx, q, job.ID, "", downloadsDir); err != nil {
		return err
	}
	dir := filepath.Join(exportsDir, "stitch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	frameOutput := filepath.Join(dir, uuidString(job.ID)+".png")
	if err := os.WriteFile(frameOutput, data, 0o600); err != nil {
		return err
	}
	return finishStitchReady(ctx, q, &db.FinishStitchJobReadyParams{ID: job.ID, FilePath: frameOutput, SizeBytes: int64(len(data))}, downloadsDir)
}

// canonicalFrameWindow returns a bounded render range around the requested frame.
// It expands through every transition touched by the context window so both
// source segments remain available for the composed frame.
func canonicalFrameWindow(snap stitch.RenderSnapshot, timeUS int64) (startUS, endUS, frameUS int64, err error) {
	if timeUS < 0 {
		return 0, 0, 0, fmt.Errorf("invalid frame timestamp")
	}
	if len(snap.Resolved) == 0 {
		return 0, 0, 0, fmt.Errorf("canonical frame snapshot has no segments")
	}
	var durationUS int64
	for _, segment := range snap.Resolved {
		if segment.DurationUS <= 0 || segment.StartUS < 0 {
			return 0, 0, 0, fmt.Errorf("canonical frame snapshot has invalid segment timing")
		}
		if end := segment.StartUS + segment.DurationUS; end > durationUS {
			durationUS = end
		}
	}
	if timeUS > durationUS {
		return 0, 0, 0, fmt.Errorf("frame timestamp %d exceeds timeline duration %d", timeUS, durationUS)
	}
	frameUS = timeUS
	frameDurationUS := int64(1_000_000 / 30)
	if snap.Document.FPS > 0 {
		frameDurationUS = int64(1_000_000 / snap.Document.FPS)
	}
	if frameUS == durationUS && frameUS > 0 {
		frameUS -= frameDurationUS
		if frameUS < 0 {
			frameUS = 0
		}
	}
	const contextUS = int64(1_000_000)
	startUS = frameUS - contextUS
	if startUS < 0 {
		startUS = 0
	}
	endUS = frameUS + contextUS
	if endUS > durationUS {
		endUS = durationUS
	}
	for changed := true; changed; {
		changed = false
		for _, segment := range snap.Resolved {
			if segment.Transition == nil || segment.Transition.DurationUS <= 0 {
				continue
			}
			transitionStart := segment.StartUS
			span := segment.Transition.DurationUS
			if segment.Transition.Kind == stitch.TransitionFadeBlack && (segment.Transition.OutUS > 0 || segment.Transition.InUS > 0) && segment.Transition.SpanUS() > span {
				span = segment.Transition.SpanUS()
			}
			for _, other := range snap.Resolved {
				if other.StartUS >= segment.StartUS {
					continue
				}
				if end := other.StartUS + other.DurationUS; end > segment.StartUS {
					if over := end - segment.StartUS; over > span {
						span = over
					}
				}
			}
			transitionEnd := transitionStart + span
			if transitionEnd > durationUS {
				transitionEnd = durationUS
			}
			if transitionEnd > startUS && transitionStart < endUS {
				if transitionStart < startUS {
					startUS = transitionStart
					changed = true
				}
				if transitionEnd > endUS {
					endUS = transitionEnd
					changed = true
				}
			}
		}
	}
	if endUS <= startUS {
		return 0, 0, 0, fmt.Errorf("frame timestamp is outside renderable timeline")
	}
	return startUS, endUS, frameUS, nil
}
