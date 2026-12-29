package encode

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
	pkgffmpeg "thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestPartialEffectKeepsSourceContextAndCaptionClock(t *testing.T) {
	snap := stitch.RenderSnapshot{Document: stitch.Document{FPS: 30, Segments: []stitch.Segment{{ID: "a", Type: "video", DurationUS: 4_000_000}}, Captions: []stitch.Caption{{StartUS: 1_700_000, EndUS: 1_900_000}}, Effects: []pkgffmpeg.TimedEffect{{ID: "a-fx", Kind: "reverse", StartUS: 1_000_000, EndUS: 2_000_000}}},
		Resolved: []stitch.ResolvedRenderSegment{{ID: "a", Type: "video", DurationUS: 4_000_000}}}
	start, end, err := sliceCanonicalWindow(&snap, 1_500_000, 1_800_000)
	if err != nil || start != 1_000_000 || end != 2_000_000 || snap.EffectTrimStartUS != 500_000 || snap.EffectTrimDurationUS != 300_000 {
		t.Fatal(start, end, snap, err)
	}
	if snap.Document.Effects[0].StartUS != 0 || snap.Document.Effects[0].EndUS != 1_000_000 || snap.Resolved[0].SourceInUS != 1_000_000 || snap.Document.Captions[0].StartUS != 200_000 || snap.Document.Captions[0].EndUS != 300_000 {
		t.Fatal(snap)
	}
}

func TestCanonicalLegacySegmentsPreservesFrozenFields(t *testing.T) {
	legacyTitle, _ := json.Marshal(map[string]any{"type": "title", "text": "Chapter", "subtitle": "One", "bg_color": "#123456", "font": "Test", "duration": 99})
	legacyClip, _ := json.Marshal(map[string]any{
		"title": "Frozen clip", "gain_db": -2.5, "look": "warm",
		"legacy_metadata": map[string]any{
			"crops":        []map[string]any{{"id": "portrait", "x": .1, "y": .2, "width": .7, "height": .8}},
			"filter_stack": []map[string]any{{"type": "brightness", "params": map[string]any{"value": .2}}},
		},
	})
	snapshot := stitch.RenderSnapshot{Resolved: []stitch.ResolvedRenderSegment{
		{ID: "gap", Type: "gap", DurationUS: 2_000_000},
		{ID: "title", Type: "title", DurationUS: 3_000_000, Legacy: legacyTitle},
		{ID: "clip", Type: "clip", VideoID: "video-1", SourceInUS: 4_000_000, DurationUS: 5_000_000, Legacy: legacyClip, Transition: &stitch.Transition{Kind: "fade", DurationUS: 500_000}},
		{ID: "export", Type: "stitch", ExportJobID: "job-1", SourceInUS: 9_000_000, DurationUS: 1_500_000},
	}}
	got, err := canonicalLegacySegments(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0].Type != "title" || got[0].BgColor != "#000000" || float64(got[0].Duration) != 2 {
		t.Fatalf("gap conversion = %#v", got[0])
	}
	if got[1].Type != "title" || got[1].Text != "Chapter" || got[1].Subtitle != "One" || float64(got[1].Duration) != 3 {
		t.Fatalf("title conversion = %#v", got[1])
	}
	clip := got[2]
	if clip.Type != "video" || clip.VideoID != "video-1" || clip.ClipID != "" || float64(clip.StartTs) != 4 || float64(clip.EndTs) != 9 || float64(clip.Duration) != 5 || float64(clip.GainDb) != -2.5 || clip.Look != "warm" {
		t.Fatalf("clip conversion = %#v", clip)
	}
	if len(clip.Crops) != 1 || len(clip.Filters) != 1 || clip.Filters[0].Type != "brightness" {
		t.Fatalf("frozen metadata not preserved: %#v", clip)
	}
	var tr stitchTransitionJSON
	if err := json.Unmarshal(clip.RawTransition, &tr); err != nil || tr.Type != "fade" || float64(tr.Duration) != .5 {
		t.Fatalf("transition = %s (%v)", clip.RawTransition, err)
	}
	if got[3].Type != "stitch" || got[3].ExportJobID != "job-1" || float64(got[3].Duration) != 1.5 {
		t.Fatalf("stitch conversion = %#v", got[3])
	}
}

func TestCanonicalGainZeroOverridesLegacyGain(t *testing.T) {
	got, err := canonicalLegacySegments(stitch.RenderSnapshot{Resolved: []stitch.ResolvedRenderSegment{{
		ID: "clip", Type: "video", VideoID: "video-1", DurationUS: 1_000_000,
		GainDB: 0, GainDBSet: true, Legacy: json.RawMessage(`{"gain_db":-8}`),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].GainDb != 0 {
		t.Fatalf("canonical unity gain lost to legacy value: got %v", got[0].GainDb)
	}
}

func TestCanonicalProjectGainAddsToSegmentGain(t *testing.T) {
	got, err := canonicalLegacySegments(stitch.RenderSnapshot{
		Document: stitch.Document{Settings: stitch.Settings{AudioGain: -3}},
		Resolved: []stitch.ResolvedRenderSegment{{ID: "clip", Type: "video", VideoID: "video-1", DurationUS: 1_000_000, GainDB: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].GainDb != -1 {
		t.Fatalf("segment plus project gain = %v, want -1 dB", got[0].GainDb)
	}
}

func TestCanonicalProjectAndSegmentGainMeasureOnSyntheticAudio(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	segments, err := canonicalLegacySegments(stitch.RenderSnapshot{
		Document: stitch.Document{Settings: stitch.Settings{AudioGain: -4}},
		Resolved: []stitch.ResolvedRenderSegment{{ID: "clip", Type: "video", VideoID: "v", DurationUS: 250_000, GainDB: -2, GainDBSet: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, filters := pkgffmpeg.AppendStitchMix(nil, nil, "", float64(segments[0].GainDb))
	filtered, err := syntheticSineRMS(ctx, ffmpeg, strings.Join(filters, ","))
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := syntheticSineRMS(ctx, ffmpeg, "")
	if err != nil {
		t.Fatal(err)
	}
	if baseline <= 0 || math.Abs(filtered/baseline-math.Pow(10, -6.0/20)) > 0.01 {
		t.Fatalf("measured RMS ratio %.4f, want -6 dB ratio %.4f", filtered/baseline, math.Pow(10, -6.0/20))
	}
}

func TestCanonicalGainMeasuresEncodedAudio(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	segments, err := canonicalLegacySegments(stitch.RenderSnapshot{
		Document: stitch.Document{Settings: stitch.Settings{AudioGain: -4}},
		Resolved: []stitch.ResolvedRenderSegment{{ID: "clip", Type: "clip", VideoID: "v", DurationUS: 250_000, GainDB: -2, GainDBSet: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, filters := pkgffmpeg.AppendStitchMix(nil, nil, "", float64(segments[0].GainDb))
	filtered := strings.Join(filters, ",")
	dir := t.TempDir()
	baselinePath, filteredPath := filepath.Join(dir, "baseline.m4a"), filepath.Join(dir, "filtered.m4a")
	encode := func(path, filter string) {
		t.Helper()
		args := []string{"-v", "error", "-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1", "-f", "lavfi", "-i", "sine=frequency=1000:duration=0.25:sample_rate=48000"}
		if filter != "" {
			args = append(args, "-af", filter)
		}
		args = append(args, "-c:a", "aac", "-b:a", "96k", "-threads:a", "1", "-y", path)
		if out, err := exec.CommandContext(ctx, ffmpeg, args...).CombinedOutput(); err != nil {
			t.Fatalf("encode %s: %v (%s)", path, err, out)
		}
	}
	encode(baselinePath, "")
	encode(filteredPath, filtered)
	baseline, err := encodedAudioRMS(ctx, ffmpeg, baselinePath)
	if err != nil {
		t.Fatal(err)
	}
	measured, err := encodedAudioRMS(ctx, ffmpeg, filteredPath)
	if err != nil {
		t.Fatal(err)
	}
	want := math.Pow(10, -6.0/20)
	if baseline <= 0 || math.Abs(measured/baseline-want) > 0.06 {
		t.Fatalf("encoded RMS ratio %.4f, want near -6 dB ratio %.4f", measured/baseline, want)
	}
	if _, err := os.Stat(filteredPath); err != nil {
		t.Fatalf("encoded output missing: %v", err)
	}
}

func encodedAudioRMS(ctx context.Context, ffmpeg, path string) (float64, error) {
	args := []string{"-v", "error", "-threads", "1", "-i", path, "-ac", "1", "-ar", "48000", "-f", "f32le", "-"}
	data, err := exec.CommandContext(ctx, ffmpeg, args...).Output()
	if err != nil {
		return 0, err
	}
	var sum float64
	count := 0
	for offset := 0; offset+4 <= len(data); offset += 4 {
		v := float64(math.Float32frombits(binary.LittleEndian.Uint32(data[offset : offset+4])))
		sum += v * v
		count++
	}
	if count == 0 {
		return 0, fmt.Errorf("ffmpeg returned no decoded audio samples")
	}
	return math.Sqrt(sum / float64(count)), nil
}

func syntheticSineRMS(ctx context.Context, ffmpeg, audioFilter string) (float64, error) {
	args := []string{"-v", "error", "-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1", "-f", "lavfi", "-i", "sine=frequency=1000:duration=0.25:sample_rate=48000"}
	if audioFilter != "" {
		args = append(args, "-af", audioFilter)
	}
	args = append(args, "-ac", "1", "-f", "f32le", "-")
	data, err := exec.CommandContext(ctx, ffmpeg, args...).Output()
	if err != nil {
		return 0, err
	}
	var sum float64
	count := 0
	for offset := 0; offset+4 <= len(data); offset += 4 {
		v := float64(math.Float32frombits(binary.LittleEndian.Uint32(data[offset : offset+4])))
		sum += v * v
		count++
	}
	if count == 0 {
		return 0, fmt.Errorf("ffmpeg returned no samples")
	}
	return math.Sqrt(sum / float64(count)), nil
}

func TestApplyCanonicalWordHighlightDoesNotMutateSnapshotDocument(t *testing.T) {
	doc := stitch.Document{Captions: []stitch.Caption{{ID: "caption", Style: stitch.CaptionStyle{WordHighlight: true}}}}
	got, highlight := applyCanonicalWordHighlight(doc, stitch.RenderOptions{WordHighlightSet: true, WordHighlight: false})
	if highlight || len(got.Captions) != 1 || got.Captions[0].Style.WordHighlight {
		t.Fatalf("override result = %+v, highlight=%t", got.Captions, highlight)
	}
	if !doc.Captions[0].Style.WordHighlight {
		t.Fatal("applying a render override mutated the immutable snapshot document")
	}
}

func TestCanonicalLegacySegmentsCopiesMulticamShots(t *testing.T) {
	snapshot := stitch.RenderSnapshot{Resolved: []stitch.ResolvedRenderSegment{{
		ID: "clip", Type: "clip", VideoID: "video-1",
		SourceInUS: 10_000_000, DurationUS: 5_000_000, ClipStartUS: 8_000_000,
		Crops: []stitch.CameraCrop{{ID: "camA", X: .625, Y: .125, Width: .375, Height: .5}},
		Shots: []stitch.CameraShot{{CropID: "camA", Start: 0, End: 3}, {CropID: "camA", Start: 3, End: 7}},
	}}}
	got, err := canonicalLegacySegments(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("len=%d", len(got))
	}
	seg := got[0]
	if seg.ClipID != "" || seg.ClipStartUS != 8_000_000 || len(seg.Crops) != 1 || len(seg.Shots) != 2 {
		t.Fatalf("multicam fields not copied from snapshot: %#v", seg)
	}
	if seg.Crops[0].ID != "camA" || seg.Shots[0].CropID != "camA" || seg.Shots[1].End != 7 {
		t.Fatalf("shots = %#v crops = %#v", seg.Shots, seg.Crops)
	}
	// The right edge of this camera meets the right edge of the source.
	if c := seg.Crops[0]; c.X != .8125 || c.Y != .375 || c.Width != .375 || c.Height != .5 {
		t.Fatalf("encoder crop lost the saved source rectangle: %+v", c)
	}
}

func TestCanonicalCameraCropAtDoubleSpeedRendersChosenPanelAndTime(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	source := filepath.Join(dir, "source.nut")
	out := filepath.Join(dir, "double.nut")
	pattern := "color=red:s=64x32:r=25:d=2,drawbox=x=32:y=0:w=32:h=32:color=lime:t=fill,drawbox=x=32:y=0:w=32:h=32:color=blue:t=fill:enable='gte(t,1)'"
	if b, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", pattern, "-c:v", "ffv1", source).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	raw := stitchSegmentJSON{Speed: 2, Crops: encoderCrops([]stitch.CameraCrop{{ID: "right", X: .5, Width: .5, Height: 1}}), Shots: encoderShots([]stitch.CameraShot{{CropID: "right", End: 2}})}
	c, shots, _, err := encoderMulticam(raw, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	seg := pkgffmpeg.Segment{Type: pkgffmpeg.SegmentClip, Input: source, Duration: time.Second, Speed: 2, Crops: c, Shots: shots}
	if err := pkgffmpeg.RunStitchExport(ctx, []pkgffmpeg.Segment{seg}, nil, out, nil, nil, 32, 32, 25, true, nil, nil, pkgffmpeg.VideoCodec("libx264"), pkgffmpeg.AudioCodec("pcm_f32le"), pkgffmpeg.ExportThreads(1)); err != nil {
		t.Fatal(err)
	}
	pixels, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", out, "-map", "0:v", "-vf", "scale=1:1", "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1").Output()
	if err != nil || len(pixels) != 25*3 || pixels[3*4+1] < 180 || pixels[3*20+2] < 180 {
		t.Fatalf("expected green then blue right panel, got %v (%v)", pixels, err)
	}
}

func TestInputRelativeShotsDropsBeforeInPoint(t *testing.T) {
	shots := encoderShots([]stitch.CameraShot{
		{CropID: "a", Start: 0, End: 2},
		{CropID: "b", Start: 2, End: 5},
		{CropID: "c", Start: 5, End: 8},
	})
	// Clip starts at 10s; segment is left-trimmed to sourceIn=13s for 3s.
	got, err := inputRelativeShots(shots, 10_000_000, 13, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 remaining shots, got %#v", got)
	}
	if got[0].CropID != "b" || got[0].Start != 0 || got[0].End != 2 {
		t.Fatalf("first remaining = %#v", got[0])
	}
	if got[1].CropID != "c" || got[1].Start != 2 || got[1].End != 3 {
		t.Fatalf("second remaining = %#v", got[1])
	}
}

func TestCanonicalSoundRangeAndManualBleeps(t *testing.T) {
	snapshot := stitch.RenderSnapshot{
		Document: stitch.Document{CensorMarks: []stitch.CensorMark{{ID: "m", StartUS: 1_000_000, EndUS: 1_400_000, Label: "hello"}}},
		Resolved: []stitch.ResolvedRenderSegment{{
			ID: "a", Type: "video", VideoID: "video-1", StartUS: 0, SourceInUS: 4_000_000, DurationUS: 5_000_000,
			AudioSplit: true, AudioInUS: 3_000_000, AudioOutUS: 8_000_000,
		}},
	}
	got, err := canonicalLegacySegments(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	seg := got[0]
	if !seg.AudioSplit || float64(seg.AudioStartTs) != 3 || float64(seg.AudioEndTs) != 8 || seg.AudioAtUS != -1_000_000 {
		t.Fatalf("audio fields %#v", seg)
	}
	if len(seg.AudioFilters) != 1 || !strings.Contains(seg.AudioFilters[0], "sin(") || len(seg.ManualCensorSpans) != 0 {
		t.Fatalf("tone bleep %#v spans %#v", seg.AudioFilters, seg.ManualCensorSpans)
	}

	silence := snapshot
	silence.Timeline.CensorMode = "silence"
	got, err = canonicalLegacySegments(silence)
	if err != nil || len(got[0].AudioFilters) != 1 || !strings.Contains(got[0].AudioFilters[0], "volume=0") {
		t.Fatalf("silence %#v %v", got, err)
	}

	clip := snapshot
	clipSegs := append([]stitch.ResolvedRenderSegment(nil), snapshot.Resolved...)
	clipSegs[0].AudioSplit = false
	clip.Resolved = clipSegs
	clip.Timeline.CensorMode = "clip"
	got, err = canonicalLegacySegments(clip)
	if err != nil || len(got[0].ManualCensorSpans) != 1 || len(got[0].AudioFilters) != 0 || got[0].AudioSplit {
		t.Fatalf("clip bed spans %#v %v", got[0], err)
	}

	sliced, err := sliceCanonicalResolved(snapshot.Resolved, 500_000, 2_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if !sliced[0].AudioSplit || sliced[0].AudioInUS != 4_500_000 || sliced[0].AudioOutUS != 6_000_000 {
		t.Fatalf("clipped sound %#v", sliced[0])
	}
	doc := rebaseCanonicalDocument(snapshot.Document, 500_000, 2_000_000)
	if len(doc.CensorMarks) != 1 || doc.CensorMarks[0].StartUS != 500_000 || doc.CensorMarks[0].EndUS != 900_000 {
		t.Fatalf("rebased marks %#v", doc.CensorMarks)
	}
}

func TestCanonicalLegacySegmentsRejectsUnknownType(t *testing.T) {
	_, err := canonicalLegacySegments(stitch.RenderSnapshot{Resolved: []stitch.ResolvedRenderSegment{{ID: "x", Type: "mystery", DurationUS: 1}}})
	if err == nil {
		t.Fatal("expected unsupported segment error")
	}
}

func TestCanonicalTitleCardUsesTextWithoutLegacyAndPreservesExplicitStyle(t *testing.T) {
	for _, raw := range []json.RawMessage{nil, json.RawMessage(`null`), json.RawMessage(`{}`)} {
		got, err := canonicalLegacySegments(stitch.RenderSnapshot{Resolved: []stitch.ResolvedRenderSegment{{ID: "card", Type: "title", Text: "Hello", DurationUS: 4000000, Legacy: raw}}})
		if err != nil {
			t.Fatal(err)
		}
		card := got[0]
		if card.Text != "Hello" || card.BgColor != "#000000" || card.TextColor != "#ffffff" || card.Font != "Tomorrow" || card.FontSize <= 0 || card.Position != "center" {
			t.Fatalf("black/unstyled card from %s: %#v", raw, card)
		}
	}
	got, err := canonicalLegacySegments(stitch.RenderSnapshot{Resolved: []stitch.ResolvedRenderSegment{{ID: "card", Type: "title", Text: "Canonical fallback", DurationUS: 4000000, Legacy: json.RawMessage(`{"text":"Legacy title","font":"UnifrakturCook","font_size":56,"bg_color":"#000000","text_color":"#f5f0e6","position":"center"}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Text != "Legacy title" || got[0].Font != "UnifrakturCook" || got[0].FontSize != 56 || got[0].TextColor != "#f5f0e6" {
		t.Fatalf("explicit title style lost: %#v", got[0])
	}
}

func TestCanonicalLookSpeedAndTransitionTiming(t *testing.T) {
	gray := stitch.PictureLook{Preset: "grayscale"}
	sepia := stitch.PictureLook{Preset: "sepia"}
	empty := stitch.PictureLook{}
	snapshot := stitch.RenderSnapshot{
		Document: stitch.Document{
			Settings: stitch.Settings{Picture: &sepia, Filter: json.RawMessage(`[{"type":"sharpen","params":{"amount":0.2}}]`)},
			Segments: []stitch.Segment{
				{ID: "graded", Type: "video", Look: &gray, Speed: 2},
				{ID: "inherit", Type: "video"},
				{ID: "plain", Type: "video", Look: &empty},
				{ID: "card", Type: "title"},
			},
		},
		Resolved: []stitch.ResolvedRenderSegment{
			{ID: "graded", Type: "video", VideoID: "v", StartUS: 0, SourceInUS: 4_000_000, DurationUS: 1_000_000, Transition: &stitch.Transition{Kind: "fade", DurationUS: 400_000}},
			{ID: "inherit", Type: "video", VideoID: "v", StartUS: 1_000_000, SourceInUS: 0, DurationUS: 2_000_000, Transition: &stitch.Transition{Kind: stitch.TransitionFadeBlack, DurationUS: 500_000}},
			{ID: "plain", Type: "video", VideoID: "v", StartUS: 2_000_000, DurationUS: 2_000_000, Transition: &stitch.Transition{Kind: stitch.TransitionFadeBlack, DurationUS: 500_000, OutUS: 200_000, InUS: 300_000}},
			{ID: "card", Type: "title", Text: "Hi", StartUS: 3_500_000, DurationUS: 1_000_000},
			{ID: "gap", Type: "gap", StartUS: 4_500_000, DurationUS: 500_000},
		},
	}
	// The inherited fade_black above overlaps by DurationUS (legacy). A saved
	// equal-half fade_black overlaps by twice DurationUS.
	snapshot.Resolved[1].StartUS = 500_000
	snapshot.Resolved[2].StartUS = 1_500_000
	got, err := canonicalLegacySegments(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !hasFilter(got[0].Filters, "grayscale") || hasFilter(got[0].Filters, "sepia") {
		t.Fatalf("segment look = %#v", got[0].Filters)
	}
	if !hasFilter(got[1].Filters, "sepia") || hasFilter(got[1].Filters, "grayscale") {
		t.Fatalf("inherited look = %#v", got[1].Filters)
	}
	if hasFilter(got[2].Filters, "sepia") || hasFilter(got[2].Filters, "grayscale") {
		t.Fatalf("empty look should remove the project grade: %#v", got[2].Filters)
	}
	if !hasFilter(got[3].Filters, "sepia") || !hasFilter(got[4].Filters, "sepia") {
		t.Fatalf("title/gap should inherit the project look: title %#v gap %#v", got[3].Filters, got[4].Filters)
	}
	video, _, err := pkgffmpeg.CompileFilterStrings(got[0].Filters, nil)
	if err != nil || !strings.Contains(strings.Join(video, ","), "hue=s=0") {
		t.Fatalf("compiled grayscale = %v %v", video, err)
	}
	neighbor, _, err := pkgffmpeg.CompileFilterStrings(got[1].Filters, nil)
	if err != nil || strings.Contains(strings.Join(neighbor, ","), "hue=s=0") {
		t.Fatalf("neighbor compiled to grayscale: %v %v", neighbor, err)
	}
	if got[0].Speed != 2 || float64(got[0].EndTs-got[0].StartTs) != 1 {
		t.Fatalf("speed should not change the output trim: speed %v start %v end %v", got[0].Speed, got[0].StartTs, got[0].EndTs)
	}
	var lead stitchTransitionJSON
	if err := json.Unmarshal(got[0].RawTransition, &lead); err != nil || lead.Type != "fade" || float64(lead.Duration) != 0 || float64(lead.In) != 0.4 || lead.Out != 0 {
		t.Fatalf("leading fade-in = %s %v", got[0].RawTransition, err)
	}
	var legacy stitchTransitionJSON
	if err := json.Unmarshal(got[1].RawTransition, &legacy); err != nil || float64(legacy.Duration) != 0.5 || legacy.Out != 0 || legacy.In != 0 {
		t.Fatalf("legacy fade_black = %s %v", got[1].RawTransition, err)
	}
	var halves stitchTransitionJSON
	equal := snapshot
	equal.Resolved = append([]stitch.ResolvedRenderSegment(nil), snapshot.Resolved...)
	equal.Resolved[1].StartUS = 0
	equal.Resolved[1].Transition = &stitch.Transition{Kind: stitch.TransitionFadeBlack, DurationUS: 500_000}
	// overlap with the 1s head is 1s, which is SpanUS for unset halves.
	equal.Resolved = []stitch.ResolvedRenderSegment{
		{ID: "graded", Type: "video", VideoID: "v", StartUS: 0, DurationUS: 2_000_000},
		{ID: "inherit", Type: "video", VideoID: "v", StartUS: 1_000_000, DurationUS: 2_000_000, Transition: &stitch.Transition{Kind: stitch.TransitionFadeBlack, DurationUS: 500_000}},
	}
	equalSegs, err := canonicalLegacySegments(equal)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(equalSegs[1].RawTransition, &halves); err != nil || float64(halves.Duration) != 1 || float64(halves.Out) != 0.5 || float64(halves.In) != 0.5 {
		t.Fatalf("equal default halves = %s %v", equalSegs[1].RawTransition, err)
	}
	var dip stitchTransitionJSON
	if err := json.Unmarshal(got[2].RawTransition, &dip); err != nil || float64(dip.Duration) != 0.5 || float64(dip.Out) != 0.2 || float64(dip.In) != 0.3 {
		t.Fatalf("unequal fade_black = %s %v", got[2].RawTransition, err)
	}
	global, err := stitch.AppendPictureFilters(snapshot.Document.Settings.Filter, nil)
	if err != nil || strings.Contains(string(global), "grayscale") || strings.Contains(string(global), "sepia") || !strings.Contains(string(global), "sharpen") {
		t.Fatalf("project look leaked into global filters: %s %v", global, err)
	}

	sliced, err := sliceCanonicalResolved(snapshot.Resolved, 500_000, 1_500_000, segmentSpeedMap(snapshot.Document))
	if err != nil {
		t.Fatal(err)
	}
	if sliced[0].ID != "graded" || sliced[0].SourceInUS != 5_000_000 || sliced[0].DurationUS != 500_000 {
		t.Fatalf("speed slice = %#v", sliced[0])
	}
}

func hasFilter(specs []pkgffmpeg.FilterSpec, kind string) bool {
	for _, spec := range specs {
		if spec.Type == kind {
			return true
		}
	}
	return false
}
