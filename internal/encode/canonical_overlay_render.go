package encode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// applyCanonicalOverlays applies the immutable overlay list in z order.
func applyCanonicalOverlays(ctx context.Context, outputPath string, snapshot stitch.RenderSnapshot) error {
	if len(snapshot.Document.Overlays) == 0 {
		return nil
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		if _, statErr := os.Stat(`C:\bin\ffmpeg.exe`); statErr != nil {
			return err
		}
		ffmpegPath = `C:\bin\ffmpeg.exe`
	}
	assets, err := verifiedOverlayAssets(snapshot)
	if err != nil {
		return err
	}
	overlays := append([]stitch.Overlay(nil), snapshot.Document.Overlays...)
	sort.SliceStable(overlays, func(i, j int) bool { return overlays[i].Z < overlays[j].Z })
	fontDir, err := writeSnapshotFonts(snapshot.Fonts)
	if err != nil && len(snapshot.Fonts) > 0 {
		return err
	}
	if fontDir != "" {
		defer os.RemoveAll(fontDir)
	}
	if _, ok := ctx.Value(overlayThreadLimitKey{}).(int); !ok {
		ctx = context.WithValue(ctx, overlayThreadLimitKey{}, exportThreadBudget(ctx))
	}
	for i, group := range groupCanonicalOverlays(overlays) {
		if err := renderOverlayGroup(ctx, ffmpegPath, outputPath, i, group, snapshot, assets, fontDir); err != nil {
			return fmt.Errorf("overlays %s: %w", quotedOverlayIDs(group), err)
		}
	}
	return nil
}

// scaleImageOverlayToCanvas maps a full-canvas image overlay onto the preview frame.
// Vector overlays stay in the original PlayRes so libass scales them onto that frame.
func scaleImageOverlayToCanvas(o stitch.Overlay, srcW, srcH, dstW, dstH int) stitch.Overlay {
	if srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 || (srcW == dstW && srcH == dstH) {
		return o
	}
	sx := float64(dstW) / float64(srcW)
	sy := float64(dstH) / float64(srcH)
	o.X *= sx
	o.Y *= sy
	o.Width *= sx
	o.Height *= sy
	return o
}

// groupCanonicalOverlays batches adjacent drawn vectors, and adjacent picture
// effects, while keeping each image on its own boundary. An effect group never
// contains a drawn vector or an image, so one ffmpeg pass can chain censors
// without painting them as ASS shapes.
func groupCanonicalOverlays(overlays []stitch.Overlay) [][]stitch.Overlay {
	var groups [][]stitch.Overlay
	for _, overlay := range overlays {
		if !overlay.Visible || overlay.EndUS <= overlay.StartUS {
			continue
		}
		last := len(groups) - 1
		if last >= 0 && sameCanonicalOverlayBatch(groups[last][0], overlay) {
			groups[last] = append(groups[last], overlay)
			continue
		}
		groups = append(groups, []stitch.Overlay{overlay})
	}
	return groups
}

// canonicalOverlayClass separates drawn vectors, raster images, and picture censors.
// A non-empty Effect is a censor even when an asset id is also set.
func canonicalOverlayClass(o stitch.Overlay) string {
	if o.Effect != "" {
		return "effect"
	}
	if o.Kind == "image" || o.AssetID != "" {
		return "image"
	}
	return "vector"
}

// sameCanonicalOverlayBatch reports whether two overlays can share one pass.
// Images are always alone. Effects batch only with effects, vectors only with vectors.
func sameCanonicalOverlayBatch(prev, next stitch.Overlay) bool {
	class := canonicalOverlayClass(prev)
	return class != "image" && class == canonicalOverlayClass(next)
}

// A vector-only stack can render with a single ASS filter in the main graph.
// Leave mixed stacks, images, and picture effects on the post pass so Z order
// is preserved and censors are not compiled to ASS.
func prepareCanonicalVectorOverlay(snapshot stitch.RenderSnapshot) (*ffmpeg.FilterSpec, func(), error) {
	groups := groupCanonicalOverlays(snapshot.Document.Overlays)
	if len(groups) != 1 || canonicalOverlayClass(groups[0][0]) != "vector" {
		return nil, func() {}, nil
	}
	if _, err := verifiedOverlayAssets(snapshot); err != nil {
		return nil, nil, err
	}
	doc := snapshot.Document
	doc.Overlays = groups[0]
	content, err := CompileCanonicalOverlays(doc)
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "rewind-stitch-overlay-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	path := filepath.Join(dir, "overlay.ass")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		cleanup()
		return nil, nil, err
	}
	fontDir, err := writeSnapshotFonts(snapshot.Fonts)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return &ffmpeg.FilterSpec{Type: "ass", Params: map[string]any{
			"filename": strings.ReplaceAll(filepath.ToSlash(path), ":", `\:`),
			"fontsdir": strings.ReplaceAll(filepath.ToSlash(fontDir), ":", `\:`),
		}}, func() {
			cleanup()
			if fontDir != "" {
				_ = os.RemoveAll(fontDir)
			}
		}, nil
}

type overlayAsset struct {
	Path string
	Hash string
	Size int64
}

type overlayThreadLimitKey struct{}

func overlayFilterThreadArgs(ctx context.Context) []string {
	if threads, ok := ctx.Value(overlayThreadLimitKey{}).(int); ok && threads > 0 {
		value := strconv.Itoa(threads)
		return []string{"-filter_threads", value}
	}
	return nil
}

func overlayCodecThreadArgs(ctx context.Context) []string {
	if threads, ok := ctx.Value(overlayThreadLimitKey{}).(int); ok && threads > 0 {
		value := strconv.Itoa(threads)
		return []string{"-threads:v", value, "-threads:a", value}
	}
	return nil
}

func verifiedOverlayAssets(snapshot stitch.RenderSnapshot) (map[string]overlayAsset, error) {
	out := map[string]overlayAsset{}
	for _, raw := range snapshot.Assets {
		var a struct {
			ID, Path, Hash string
			Size           int64
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("invalid overlay asset metadata: %w", err)
		}
		if a.ID == "" || a.Path == "" {
			return nil, fmt.Errorf("overlay asset metadata missing id/path")
		}
		st, err := os.Stat(a.Path)
		if err != nil {
			return nil, fmt.Errorf("asset %q: %w", a.ID, err)
		}
		if a.Size > 0 && st.Size() != a.Size {
			return nil, fmt.Errorf("asset %q size changed", a.ID)
		}
		data, err := os.ReadFile(a.Path)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		if a.Hash != "" && !strings.EqualFold(a.Hash, hex.EncodeToString(sum[:])) {
			return nil, fmt.Errorf("asset %q hash changed", a.ID)
		}
		out[a.ID] = overlayAsset{Path: a.Path, Hash: a.Hash, Size: st.Size()}
	}
	return out, nil
}

// renderOverlayGroup uses the same encoder, fallback and file replacement
// for every kind of layer. Keep the last good file until the pass succeeds.
func renderOverlayGroup(ctx context.Context, ffmpegPath, output string, index int, group []stitch.Overlay, snapshot stitch.RenderSnapshot, assets map[string]overlayAsset, fontDir string) error {
	format := "mp4"
	if strings.EqualFold(filepath.Ext(output), ".webm") {
		format = "webm"
	}
	base := filepath.Join(filepath.Dir(output), fmt.Sprintf(".%s.overlay-%d", filepath.Base(output), index))
	tmp := base + ".tmp." + format
	defer os.Remove(tmp)
	var filter string
	var inputs, maps []string
	w, h := snapshot.Document.Width, snapshot.Document.Height
	quality := snapshot.Options.Quality
	switch canonicalOverlayClass(group[0]) {
	case "effect":
		if ffmpeg.PreviewQuality(quality) {
			pw, ph := ffmpeg.PreviewCanvasSize(w, h)
			for i, o := range group {
				group[i] = ScaleRegionOverlay(o, w, h, pw, ph)
			}
			w, h = pw, ph
		}
		graph, err := RegionEffectGraph("0:v", group, w, h)
		if err != nil {
			return err
		}
		filter, maps = graph, []string{"[v]", "0:a?"}
	case "image":
		o := group[0]
		if ffmpeg.PreviewQuality(quality) {
			pw, ph := ffmpeg.PreviewCanvasSize(w, h)
			o = scaleImageOverlayToCanvas(o, w, h, pw, ph)
		}
		asset, ok := assets[o.AssetID]
		if !ok {
			return fmt.Errorf("asset %q is missing", o.AssetID)
		}
		filter = imageOverlayGraph(o)
		inputs, maps = []string{asset.Path}, []string{"[v]", "0:a?"}
	default:
		ass, err := CompileCanonicalOverlays(stitch.Document{Width: w, Height: h, Overlays: group})
		if err != nil {
			return err
		}
		path := base + ".ass"
		defer os.Remove(path)
		if err := os.WriteFile(path, []byte(ass), 0o600); err != nil {
			return err
		}
		filter = "ass=filename='" + escapeFFmpegFilterPath(path) + "'"
		if fontDir != "" {
			filter += ":fontsdir='" + escapeFFmpegFilterPath(fontDir) + "'"
		}
	}
	args, cpuArgs := canonicalOverlayPassArgs(ctx, output, tmp, format, quality, filter, inputs, maps)
	if len(inputs) > 0 {
		args = loopSecondImageInput(args)
		cpuArgs = loopSecondImageInput(cpuArgs)
	}
	if err := ffmpeg.RunWithEncoderRetryPath(ctx, ffmpegPath, args, cpuArgs, nil, nil); err != nil {
		return err
	}
	return os.Rename(tmp, output)
}

func quotedOverlayIDs(overlays []stitch.Overlay) string {
	parts := make([]string, len(overlays))
	for i, overlay := range overlays {
		parts[i] = strconv.Quote(overlay.ID)
	}
	return strings.Join(parts, ", ")
}

func imageOverlayGraph(o stitch.Overlay) string {
	w, h := int(o.Width), int(o.Height)
	if w <= 0 {
		w = -1
	}
	if h <= 0 {
		h = -1
	}
	chain := fmt.Sprintf("[1:v]format=rgba,scale=%d:%d", w, h)
	if o.Rotation != 0 {
		chain += fmt.Sprintf(",rotate=%f*PI/180:fillcolor=none", o.Rotation)
	}
	return chain + fmt.Sprintf(",colorchannelmixer=aa=%.6f[ov];[0:v][ov]overlay=x=%.3f:y=%.3f:enable='%s':eof_action=pass:shortest=1[v]", clamp(o.Opacity, 0, 1), o.X, o.Y, enableExpr(o.StartUS, o.EndUS))
}

// canonicalOverlayPassArgs builds a quality-matched overlay transcode and its
// eligible CPU fallback. Extra inputs and maps select a filter-complex pass.
func canonicalOverlayPassArgs(ctx context.Context, input, output, format, quality, videoFilter string, extraInputs, maps []string) ([]string, []string) {
	if quality == "" {
		quality = "high"
	}
	threads, _ := ctx.Value(overlayThreadLimitKey{}).(int)
	encoder := ffmpeg.ExportVideoOptions(format, runtimecfg.String(ctx, "processing.export_encoder"), quality)
	return buildCanonicalOverlayPassArgs(ctx, input, output, format, quality, videoFilter, extraInputs, maps, threads, encoder)
}

func buildCanonicalOverlayPassArgs(ctx context.Context, input, output, format, quality, videoFilter string, extraInputs, maps []string, threads int, encoder []ffmpeg.Option) ([]string, []string) {
	video, audio, _ := ffmpeg.ExportPresetForFormat(format, quality)
	options := append([]ffmpeg.Option(nil), video...)
	if format == "webm" {
		options = append(options, audio...)
	} else {
		options = append(options, ffmpeg.AudioCodec("copy"))
	}
	options = append(options, ffmpeg.ExportThreads(threads))
	options = append(options, encoder...)
	useGraph := len(extraInputs) > 0 || len(maps) > 0
	if !useGraph {
		options = append(options, ffmpeg.Filter(videoFilter), ffmpeg.MapStream("0:v:0"), ffmpeg.MapStream("0:a?"))
	}
	cmd := ffmpeg.NewCommand(input, output, options...)
	if useGraph {
		cmd.UseFilterComplex(extraInputs, videoFilter, maps)
	}
	args := append([]string{"-hide_banner", "-loglevel", "error"}, overlayFilterThreadArgs(ctx)...)
	args = append(args, cmd.Build()[1:]...)
	return ffmpeg.ResolveEncoderArgs(args)
}

func loopSecondImageInput(args []string) []string {
	seen := 0
	for i, arg := range args {
		if arg == "-i" {
			seen++
			if seen == 2 {
				out := make([]string, 0, len(args)+2)
				out = append(out, args[:i]...)
				out = append(out, "-loop", "1")
				out = append(out, args[i:]...)
				return out
			}
		}
	}
	return args
}
