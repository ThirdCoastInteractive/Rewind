package encode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/audiobeds"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

const (
	maxCanonicalProxyUS    = int64(4_000_000)
	maxCanonicalProxyBytes = int64(24 << 20)
)

// RenderCanonicalProxy renders a bounded low-resolution project range to an
// in-memory fragmented MP4. It never queues work or creates output files.
func RenderCanonicalProxy(ctx context.Context, q *db.Queries, exportsDir, downloadsDir string, snapshot stitch.RenderSnapshot, atUS, durationUS int64) ([]byte, error) {
	if atUS < 0 {
		return nil, fmt.Errorf("proxy timestamp must be nonnegative")
	}
	if durationUS <= 0 {
		durationUS = 3_000_000
	}
	if durationUS > maxCanonicalProxyUS {
		return nil, fmt.Errorf("proxy duration exceeds %d seconds", maxCanonicalProxyUS/1_000_000)
	}
	select {
	case canonicalFrameSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-canonicalFrameSlots }()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	duration := snapshot.Timeline.DurationUS
	for _, s := range snapshot.Resolved {
		if end := s.StartUS + s.DurationUS; end > duration {
			duration = end
		}
	}
	if duration <= 0 || atUS > duration {
		return nil, fmt.Errorf("proxy timestamp %d exceeds timeline duration %d", atUS, duration)
	}
	start := atUS - durationUS/2
	if start < 0 {
		start = 0
	}
	end := start + durationUS
	if end > duration {
		end = duration
		start = end - durationUS
		if start < 0 {
			start = 0
		}
	}
	snapshot.Document.Overlays = stitch.ClockTextOverlays(snapshot.Document.Overlays, snapshot.Timeline.OverlayClocks, start, end)
	readStart, readEnd, err := sliceCanonicalWindow(&snapshot, start, end)
	if err != nil {
		return nil, err
	}
	snapshot.Timeline = rebaseCanonicalTimeline(snapshot.Timeline, readStart, readEnd)
	snapshot.Options.Scope, snapshot.Options.StartUS, snapshot.Options.EndUS = "range", 0, end-start
	snapshot.Options.FrameTimeUS = atUS - start
	proxyW, proxyH := CanonicalProxyDimensions(snapshot.Document.Width, snapshot.Document.Height)
	if proxyW <= 0 || proxyH <= 0 {
		return nil, fmt.Errorf("proxy canvas dimensions are invalid")
	}
	if snapshot.Document.FPS <= 0 || (snapshot.Document.FPS > 24 && len(snapshot.Document.Effects) == 0) {
		snapshot.Document.FPS = 24
	}
	segments, err := canonicalLegacySegments(snapshot)
	if err != nil {
		return nil, err
	}
	var censorSample string
	if snapshot.Options.Censor != nil && snapshot.Options.Censor.Enabled && snapshot.Options.Censor.Mode == "clip" {
		bed, ok := audiobeds.Lookup(snapshot.Options.Censor.Clip)
		if !ok {
			return nil, fmt.Errorf("uploaded censor sound %q is missing or invalid", snapshot.Options.Censor.Clip)
		}
		censorSample = bed.Path
	}
	if snapshot.Options.Censor != nil && snapshot.Options.Censor.Enabled {
		for i := range segments {
			if segments[i].Type != "video" {
				continue
			}
			var intervals []stitch.TimelineCensorInterval
			for _, v := range snapshot.Timeline.CensorIntervals {
				if v.SegmentID == segments[i].SegmentID {
					intervals = append(intervals, v)
				}
			}
			// Proxy filters already contain segment-local times. Camera cuts
			// must not restart that clock on each picture fragment.
			s := &segments[i]
			if len(intervals) > 0 && !s.AudioSplit && s.Layout != nil && len(s.Layout.Keyframes) > 0 {
				s.AudioSplit = true
				s.AudioStartTs, s.AudioEndTs, s.AudioAtUS = s.StartTs, s.EndTs, s.TimelineStartUS
			}
			originUS := segments[i].TimelineStartUS
			if segments[i].AudioSplit {
				originUS = segments[i].AudioAtUS
			}
			spans := make([]censor.Span, 0, len(intervals))
			for _, v := range intervals {
				if v.Manual {
					continue
				}
				spans = append(spans, censor.Span{Start: float64(v.StartUS-originUS) / 1e6, End: float64(v.EndUS-originUS) / 1e6, Word: v.Word})
			}
			if snapshot.Options.Censor.Mode == "clip" {
				segments[i].ProxyCensorSample = censorSample
				// Manual intervals belong to the document, without a segment ID.
				// applyCanonicalSound already clipped them to the sound range.
				segments[i].ProxyCensorSpans = censor.ForAudio(append(spans, s.ManualCensorSpans...))
			} else if snapshot.Options.Censor.Mode == "pitch" {
				if f := censor.PitchFilter(spans, snapshot.Options.Censor.Pitch); f != "" {
					segments[i].AudioFilters = append(segments[i].AudioFilters, f)
				}
			} else if snapshot.Options.Censor.Mode == "tone" {
				if f := censor.ToneFilter(spans, snapshot.Options.Censor.ToneHz); f != "" {
					segments[i].AudioFilters = append(segments[i].AudioFilters, f)
				}
			} else if f := censor.SilenceFilter(spans); f != "" {
				segments[i].AudioFilters = append(segments[i].AudioFilters, f)
			}
		}
	}
	segmentsJSON, err := json.Marshal(segments)
	if err != nil {
		return nil, err
	}
	global, err := stitch.AppendPictureFilters(snapshot.Document.Settings.Filter, nil)
	if err != nil {
		return nil, err
	}
	if len(global) == 0 || string(global) == "null" {
		global = []byte("[]")
	}
	var globalFilters []ffmpeg.FilterSpec
	job := &db.FindAndLockPendingStitchJobRow{Title: "direct proxy", Format: "mp4", Quality: "low", Segments: segmentsJSON, GlobalFilters: global, RenderKind: "proxy"}
	job.DocumentSnapshot, err = json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	job.RenderOptions, err = json.Marshal(snapshot.Options)
	if err != nil {
		return nil, err
	}
	var extra []*os.File
	fontsDir, err := snapshotRenderFontsDir(snapshot,
		snapshot.Options.CaptionMode == "burn" && len(snapshot.Document.Captions) > 0 || hasVisibleVectorOverlay(snapshot.Document.Overlays))
	if err != nil {
		return nil, err
	}
	if fontsDir != "" {
		defer os.RemoveAll(fontsDir)
	}
	defer func() {
		for _, f := range extra {
			closeRenderAsset(f)
		}
	}()
	if snapshot.Options.CaptionMode == "burn" && len(snapshot.Document.Captions) > 0 {
		doc := snapshot.Document
		wordHighlight := snapshot.Options.WordHighlight
		doc, wordHighlight = applyCanonicalWordHighlight(doc, snapshot.Options)
		if snapshot.Options.Censor != nil {
			doc = maskCaptionDocument(doc, *snapshot.Options.Censor)
		}
		ass, e := CompileCanonicalCaptions(doc, "ass", wordHighlight)
		if e != nil {
			return nil, e
		}
		f, path, e := newAnonymousRenderAsset("rewind-canonical-proxy-captions", []byte(ass), 3+len(extra))
		if e != nil {
			return nil, e
		}
		extra = append(extra, f)
		filters := []ffmpeg.FilterSpec{}
		if err := json.Unmarshal(job.GlobalFilters, &filters); err != nil {
			return nil, err
		}
		filters = append(filters, ffmpeg.FilterSpec{Type: "ass", Params: map[string]any{
			"filename": escapeFFmpegFilterPath(path),
			"fontsdir": escapeFFmpegFilterPath(fontsDir),
		}})
		job.GlobalFilters, _ = json.Marshal(filters)
	}
	if err = json.Unmarshal(job.GlobalFilters, &globalFilters); err != nil {
		return nil, err
	}
	globalFilters = append(globalFilters, ffmpeg.FilterSpec{Type: "scale", Params: map[string]any{"width": proxyW, "height": proxyH}})
	job.GlobalFilters, err = json.Marshal(globalFilters)
	if err != nil {
		return nil, err
	}
	var data []byte
	proxy := &directProxyOutput{Data: &data, MaxBytes: maxCanonicalProxyBytes, ExtraFiles: extra}
	if err := processStitchBodyWithOutput(ctx, q, exportsDir, downloadsDir, job, nil, false, nil, proxy); err != nil {
		return nil, err
	}
	if err := applyCanonicalProxyOverlays(ctx, &data, scaledProxySnapshot(snapshot, proxyW, proxyH), fontsDir); err != nil {
		return nil, err
	}
	if len(data) < 12 || !bytes.Contains(data[:min(len(data), 64)], []byte("ftyp")) {
		return nil, fmt.Errorf("proxy renderer returned invalid fragmented MP4 data")
	}
	return data, nil
}

func hasVisibleVectorOverlay(overlays []stitch.Overlay) bool {
	for _, overlay := range overlays {
		if overlay.Visible && canonicalOverlayClass(overlay) == "vector" {
			return true
		}
	}
	return false
}

func windowTimelineCaptions(cues []stitch.TimelineCaption, start, end int64) []stitch.TimelineCaption {
	var out []stitch.TimelineCaption
	for _, c := range cues {
		if clipped, ok := windowCaption(c.Caption, start, end); ok {
			c.Caption = clipped
			out = append(out, c)
		}
	}
	return out
}

func rebaseCanonicalTimeline(t stitch.Timeline, start, end int64) stitch.Timeline {
	out := t
	out.DurationUS = end - start
	out.Captions = windowTimelineCaptions(t.Captions, start, end)
	out.PreviewCaptions = windowTimelineCaptions(t.PreviewCaptions, start, end)
	out.Segments = slices.Clone(t.Segments)
	out.CensorIntervals = nil
	for _, c := range t.CensorIntervals {
		if c.EndUS <= start || c.StartUS >= end {
			continue
		}
		c.StartUS = max(c.StartUS, start) - start
		c.EndUS = min(c.EndUS, end) - start
		out.CensorIntervals = append(out.CensorIntervals, c)
	}
	for i := range out.Segments {
		s := &out.Segments[i]
		s.LayoutSpans = slices.Clone(s.LayoutSpans)
		s.CameraSpans = slices.Clone(s.CameraSpans)
		s.StartUS -= start
		s.EndUS -= start
		for j := range s.LayoutSpans {
			s.LayoutSpans[j].StartUS -= start
			s.LayoutSpans[j].EndUS -= start
		}
		for j := range s.CameraSpans {
			s.CameraSpans[j].StartUS -= start
			s.CameraSpans[j].EndUS -= start
		}
		if s.AudioSplit {
			if s.AudioEndUS <= start || s.AudioStartUS >= end {
				s.AudioSplit = false
				s.AudioStartUS = 0
				s.AudioEndUS = 0
			} else {
				if s.AudioStartUS < start {
					s.AudioStartUS = start
				}
				if s.AudioEndUS > end {
					s.AudioEndUS = end
				}
				s.AudioStartUS -= start
				s.AudioEndUS -= start
			}
		}
	}
	return out
}

// CanonicalProxyDimensions returns the encoded size of a motion preview.
func CanonicalProxyDimensions(width, height int) (int, int) {
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	if width >= height {
		h := 360
		w := int(float64(width)*float64(h)/float64(height) + 0.5)
		w = (w + 1) &^ 1
		return w, h
	}
	w := int(float64(height)*360/float64(width) + 0.5)
	w = (w + 1) &^ 1
	return 360, w
}

func scaledProxySnapshot(snapshot stitch.RenderSnapshot, width, height int) stitch.RenderSnapshot {
	oldW, oldH := snapshot.Document.Width, snapshot.Document.Height
	if oldW <= 0 || oldH <= 0 {
		return snapshot
	}
	sy := float64(height) / float64(oldH)
	snapshot.Document.Width, snapshot.Document.Height = width, height
	overlays := make([]stitch.Overlay, len(snapshot.Document.Overlays))
	for i, o := range snapshot.Document.Overlays {
		o.FontSize *= sy
		overlays[i] = ScaleRegionOverlay(o, oldW, oldH, width, height)
	}
	snapshot.Document.Overlays = overlays
	return snapshot
}

func applyCanonicalProxyOverlays(ctx context.Context, mp4 *[]byte, snapshot stitch.RenderSnapshot, fontsDir string) error {
	assets, err := verifiedOverlayAssets(snapshot)
	if err != nil {
		return err
	}
	var overlays []stitch.Overlay
	for _, o := range snapshot.Document.Overlays {
		if o.Visible {
			overlays = append(overlays, o)
		}
	}
	sort.SliceStable(overlays, func(i, j int) bool { return overlays[i].Z < overlays[j].Z })
	for _, group := range groupCanonicalOverlays(overlays) {
		o := group[0]
		args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-i", "pipe:0"}
		var extra []*os.File
		switch canonicalOverlayClass(o) {
		case "effect":
			graph, err := RegionEffectGraph("0:v", group, snapshot.Document.Width, snapshot.Document.Height)
			if err != nil {
				return err
			}
			args = append(args, "-filter_complex", graph, "-map", "[v]", "-map", "0:a?")
		case "image":
			asset, ok := assets[o.AssetID]
			if !ok {
				return fmt.Errorf("overlay %q asset %q is missing", o.ID, o.AssetID)
			}
			args = append(args, "-loop", "1", "-i", asset.Path)
			args = append(args, "-filter_complex", imageOverlayGraph(o), "-map", "[v]", "-map", "0:a?")
		default:
			ass, e := CompileCanonicalOverlays(stitch.Document{Width: snapshot.Document.Width, Height: snapshot.Document.Height, Overlays: group})
			if e != nil {
				return e
			}
			f, path, e := newAnonymousRenderAsset("rewind-canonical-proxy-overlay", []byte(ass), 3)
			if e != nil {
				return e
			}
			extra = append(extra, f)
			args = append(args, "-vf", "ass=filename='"+escapeFFmpegFilterPath(path)+"':fontsdir='"+escapeFFmpegFilterPath(fontsDir)+"'", "-map", "0:v:0", "-map", "0:a?")
		}
		args = append(args, "-c:v", "libx264", "-preset", "ultrafast", "-crf", "30", "-pix_fmt", "yuv420p", "-c:a", "copy", "-movflags", "+frag_keyframe+empty_moov+default_base_moof", "-f", "mp4", "pipe:1")
		out, e := runFFmpegOutputEnv(ctx, args, bytes.NewReader(*mp4), extra, maxCanonicalProxyBytes, nil)
		for _, f := range extra {
			closeRenderAsset(f)
		}
		if e != nil {
			return fmt.Errorf("overlay %q: %w", o.ID, e)
		}
		*mp4 = out
	}
	return nil
}
