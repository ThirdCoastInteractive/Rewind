package stitch

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"thirdcoast.systems/rewind/internal/poster"
)

// SafeProblem is one layer, caption, overlay, or face that enters a no-go zone.
type SafeProblem struct {
	Layer string     `json:"layer"`
	Kind  string     `json:"kind"`
	Box   [4]float64 `json:"box"`
}

// SafeHit is one shot from the teaser render plan.
type SafeHit struct {
	ShotIndex int           `json:"shot_index"`
	Start     float64       `json:"start"`
	End       float64       `json:"end"`
	OK        bool          `json:"ok"`
	Problems  []SafeProblem `json:"problems"`
}

// SafeReport is the geometry check for every shot in the plan.
// Warnings is left empty when faces were not checked; the caller adds faces_unchecked.
type SafeReport struct {
	OK       bool      `json:"ok"`
	Warnings []string  `json:"warnings"`
	Shots    []SafeHit `json:"shots"`
}

type frameLayer struct {
	name       string
	box        [4]float64
	filler     bool
	background bool
}

type planShot struct {
	index   int
	start   float64
	end     float64
	layout  *TeaserLayout
	segment string
}

// CheckTeaserSafeZone measures each shot in the teaser render plan against the
// shared 1080x1920 no-go. It does not decode frames. Filler and background
// plates are ignored. A box fails when any corner or its x/y extent enters
// the bottom 25% or the right 15%. Both zones are two problems.
func CheckTeaserSafeZone(doc Document, facesChecked bool, faceBoxes [][4]float64) SafeReport {
	report := SafeReport{OK: true, Warnings: []string{}, Shots: []SafeHit{}}
	w, h := frameSize(doc)
	for _, shot := range planShots(doc) {
		layers := shotLayers(shot.layout, w, h)
		hit := SafeHit{ShotIndex: shot.index, Start: shot.start, End: shot.end, OK: true, Problems: []SafeProblem{}}
		for _, layer := range layers {
			if layer.filler || layer.background {
				continue
			}
			hit.Problems = append(hit.Problems, zoneProblems(layer.name, "", layer.box)...)
		}
		for _, c := range doc.Captions {
			if !captionOnShot(c, shot) {
				continue
			}
			box := captionBox(w, h, c, shotSeam(shot, h, w))
			hit.Problems = append(hit.Problems, zoneProblems(c.ID, "", box)...)
		}
		for _, o := range doc.Overlays {
			if !overlayOnShot(o, shot) {
				continue
			}
			box, ok := overlayBox(o)
			if !ok {
				continue
			}
			hit.Problems = append(hit.Problems, zoneProblems(o.ID, "", box)...)
		}
		if facesChecked {
			for i, face := range faceBoxes {
				if faceOnFillerOnly(face, layers) {
					continue
				}
				hit.Problems = append(hit.Problems, zoneProblems(faceLayer(i), "face", face)...)
			}
		}
		if len(hit.Problems) > 0 {
			hit.OK = false
			report.OK = false
		}
		report.Shots = append(report.Shots, hit)
	}
	return report
}

func faceLayer(i int) string {
	return "face:" + strconv.Itoa(i)
}

func zoneProblems(layer, kind string, box [4]float64) []SafeProblem {
	bottom, right := poster.NoGoHits(box)
	var out []SafeProblem
	if bottom {
		k := "bottom"
		if kind != "" {
			k = kind
		}
		out = append(out, SafeProblem{Layer: layer, Kind: k, Box: box})
	}
	if right {
		k := "right"
		if kind != "" {
			k = kind
		}
		out = append(out, SafeProblem{Layer: layer, Kind: k, Box: box})
	}
	return out
}

func planShots(doc Document) []planShot {
	ordered := append([]Segment(nil), doc.Segments...)
	sortSegments(ordered)
	var shots []planShot
	for _, seg := range ordered {
		dur := float64(seg.DurationUS) / 1e6
		if dur <= 0 {
			continue
		}
		base := float64(seg.StartUS) / 1e6
		for _, sp := range layoutSpans(seg.Layout, dur) {
			shots = append(shots, planShot{
				index:   len(shots),
				start:   base + sp.at,
				end:     base + sp.at + sp.dur,
				layout:  sp.layout,
				segment: seg.ID,
			})
		}
	}
	return shots
}

func sortSegments(segs []Segment) {
	sort.SliceStable(segs, func(i, j int) bool { return segs[i].StartUS < segs[j].StartUS })
}

type layoutSpan struct {
	at, dur float64
	layout  *TeaserLayout
}

// layoutSpans matches the render plan: one piece per layout keyframe, same as layoutPieces.
func layoutSpans(layout *TeaserLayout, dur float64) []layoutSpan {
	if dur <= 0 {
		return nil
	}
	if layout == nil || len(layout.Keyframes) == 0 {
		return []layoutSpan{{at: 0, dur: dur, layout: layout}}
	}
	base := *layout
	base.Keyframes = nil
	base.Crops = append([]TeaserCrop(nil), layout.Crops...)
	cursor := 0.0
	current := base
	spans := make([]layoutSpan, 0, len(layout.Keyframes)+1)
	for _, key := range layout.Keyframes {
		if key.At < cursor || key.At >= dur {
			continue
		}
		if key.At > cursor {
			l := current
			l.Crops = append([]TeaserCrop(nil), current.Crops...)
			spans = append(spans, layoutSpan{at: cursor, dur: key.At - cursor, layout: &l})
		}
		current = base
		current.Crops = append([]TeaserCrop(nil), base.Crops...)
		if key.Split != "" {
			current.Split = key.Split
		}
		current.Crops = append([]TeaserCrop(nil), key.Crops...)
		cursor = key.At
	}
	if cursor < dur {
		l := current
		l.Crops = append([]TeaserCrop(nil), current.Crops...)
		spans = append(spans, layoutSpan{at: cursor, dur: dur - cursor, layout: &l})
	}
	if len(spans) == 0 {
		l := base
		return []layoutSpan{{at: 0, dur: dur, layout: &l}}
	}
	return spans
}

func shotLayers(layout *TeaserLayout, w, h int) []frameLayer {
	if w <= 0 || h <= 0 {
		return nil
	}
	if layout == nil {
		return nil
	}
	if stack916(layout, w, h) {
		return stack916Layers(w, h)
	}
	switch layout.Mode {
	case TeaserLayoutSingleSpeaker:
		return []frameLayer{classify("subject", "subject", fullFrame(w, h), w)}
	case TeaserLayoutTwoSpeakers:
		top, bot := paneHeights(layout.Split, h)
		return []frameLayer{
			classify("top", "subject", [4]float64{0, 0, float64(w), float64(top)}, w),
			classify("bottom", "subject", [4]float64{0, float64(top), float64(w), float64(bot)}, w),
		}
	case TeaserLayoutScreenHosts:
		screenH := h * 62 / 100
		if screenH%2 != 0 {
			screenH--
		}
		hostH := h - screenH
		leftW := w / 2
		return []frameLayer{
			classify("screen", "subject", [4]float64{0, 0, float64(w), float64(screenH)}, w),
			classify("host_a", "host", [4]float64{0, float64(screenH), float64(leftW), float64(hostH)}, w),
			classify("host_b", "host", [4]float64{float64(leftW), float64(screenH), float64(w - leftW), float64(hostH)}, w),
		}
	case TeaserLayoutPictureInPicture:
		insetW := w * 32 / 100
		if insetW%2 != 0 {
			insetW--
		}
		insetH := insetW
		if insetH < 2 {
			insetH = 2
		}
		return []frameLayer{
			classify("background", "background", fullFrame(w, h), w),
			classify("pip", "pip", [4]float64{float64(w - insetW), float64(h - insetH), float64(insetW), float64(insetH)}, w),
		}
	case TeaserLayoutPreserveScene:
		return []frameLayer{classify("background", "background", fullFrame(w, h), w)}
	default:
		return []frameLayer{classify("background", "background", fullFrame(w, h), w)}
	}
}

// stack916 is the poster 75/25 plate: top 1440, filler bottom 480, host inset.
func stack916(layout *TeaserLayout, w, h int) bool {
	if layout == nil || w != poster.FrameW || h != poster.FrameH || layout.Mode != TeaserLayoutTwoSpeakers {
		return false
	}
	split, err := NormalizeTeaserSplit(layout.Split)
	return err == nil && split == "75/25"
}

func stack916Layers(w, h int) []frameLayer {
	g := poster.GeometryForLayout("stack916", float64(w), float64(h))
	return []frameLayer{
		classify("subject", "subject", box4(g.TopPanel), w),
		classify("filler", "filler", box4(g.BottomPanel), w),
		classify("host", "host", box4(g.HostBox), w),
	}
}

func box4(b poster.Box) [4]float64 {
	return [4]float64{b.X, b.Y, b.W, b.H}
}

func fullFrame(w, h int) [4]float64 {
	return [4]float64{0, 0, float64(w), float64(h)}
}

// classify marks filler strips and full-bleed video plates as skippable.
// The plate is the picture under the platform UI. Insets stay checked.
func classify(name, role string, box [4]float64, width int) frameLayer {
	l := frameLayer{name: name, box: box}
	if role == "filler" {
		l.filler = true
	}
	if role == "background" || role == "bg" {
		l.background = true
	}
	if fullBleed(box, width) && role != "host" && role != "pip" {
		l.background = true
	}
	return l
}

func fullBleed(box [4]float64, width int) bool {
	return width > 0 && box[2] > 0 && box[0] <= 0.5 && box[0]+box[2] >= float64(width)-0.5
}

func paneHeights(split string, height int) (top, bot int) {
	top = height / 2
	if a, ok := splitPercent(split); ok {
		top = int(math.Round(float64(height) * a / 100))
		if top%2 != 0 {
			top--
		}
	}
	if top < 2 || top > height-2 {
		top = height / 2
	}
	return top, height - top
}

func splitPercent(split string) (float64, bool) {
	normalized, err := NormalizeTeaserSplit(split)
	if err != nil || normalized == "" || normalized == "cam_top_pip" {
		return 0, false
	}
	parts := strings.Split(normalized, "/")
	if len(parts) != 2 {
		return 0, false
	}
	v, err := strconv.ParseFloat(parts[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func shotSeam(shot planShot, h, w int) bool {
	return shot.layout != nil && shot.layout.Mode == TeaserLayoutTwoSpeakers && h > w
}

func captionOnShot(c Caption, shot planShot) bool {
	if c.SegmentID != "" && c.SegmentID != shot.segment {
		return false
	}
	start := float64(c.StartUS) / 1e6
	end := float64(c.EndUS) / 1e6
	return end > shot.start && start < shot.end
}

func overlayOnShot(o Overlay, shot planShot) bool {
	if !o.Visible || o.Opacity <= 0 {
		return false
	}
	start := float64(o.StartUS) / 1e6
	end := float64(o.EndUS) / 1e6
	return end > shot.start && start < shot.end
}

// captionBox is the check_teaser block: runes * fontSize * 0.6, centered on a
// seam anchor. A lower-third anchor is the bottom of the line.
func captionBox(w, h int, c Caption, seam bool) [4]float64 {
	if w <= 0 {
		w = poster.FrameW
	}
	if h <= 0 {
		h = poster.FrameH
	}
	style := c.Style
	x, y := style.X, style.Y
	fs := style.FontSize
	if fs <= 0 {
		fs = defaultCaptionSize(w, h)
	}
	unset := !style.PositionSet && x == 0 && y == 0
	if unset {
		preset := CaptionPositionLowerThird
		if seam {
			preset = CaptionPositionSeam
		}
		if ax, ay, err := PlaceCaptionAnchor(w, h, preset, fs); err == nil {
			x, y = ax, ay
		}
	} else if style.SafeArea {
		x = clampF(x, float64(w)*0.1, float64(w)*0.9)
		y = clampF(y, float64(h)*0.1, float64(h)*0.9)
	}
	bw, bh := captionExtent(c.Text, fs, style.LineHeight)
	if CaptionUsesCenterAlignment(h, y) {
		return [4]float64{x - bw/2, y - bh/2, bw, bh}
	}
	return [4]float64{x - bw/2, y - bh, bw, bh}
}

func defaultCaptionSize(w, h int) float64 {
	fs := 64 * math.Min(float64(w)/float64(poster.FrameW), float64(h)/float64(poster.FrameH))
	if fs < 24 {
		fs = 24
	}
	if fs > 96 {
		fs = 96
	}
	return fs
}

func captionExtent(text string, fs, lineHeight float64) (float64, float64) {
	if fs <= 0 {
		return 0, 0
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 {
		lines = []string{""}
	}
	maxRunes := 0
	for _, line := range lines {
		if n := utf8.RuneCountInString(line); n > maxRunes {
			maxRunes = n
		}
	}
	if maxRunes < 1 {
		maxRunes = 1
	}
	lh := fs * 1.2
	if lineHeight > 0 {
		lh = fs * lineHeight
	}
	return float64(maxRunes) * fs * 0.6, lh * float64(len(lines))
}

func overlayBox(o Overlay) ([4]float64, bool) {
	if o.Width > 0 && o.Height > 0 {
		return [4]float64{o.X, o.Y, o.Width, o.Height}, true
	}
	if len(o.Points) == 0 {
		return [4]float64{}, false
	}
	minX, minY := o.Points[0].X, o.Points[0].Y
	maxX, maxY := minX, minY
	for _, p := range o.Points[1:] {
		if p.X < minX {
			minX = p.X
		}
		if p.Y < minY {
			minY = p.Y
		}
		if p.X > maxX {
			maxX = p.X
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}
	if maxX <= minX && maxY <= minY {
		return [4]float64{}, false
	}
	return [4]float64{minX, minY, maxX - minX, maxY - minY}, true
}

func faceOnFillerOnly(face [4]float64, layers []frameLayer) bool {
	if face[2] <= 0 || face[3] <= 0 {
		return false
	}
	inside := false
	for _, l := range layers {
		if l.filler && containsBox(l.box, face) {
			inside = true
			break
		}
	}
	if !inside {
		return false
	}
	for _, l := range layers {
		if l.filler || l.background {
			continue
		}
		if intersectsBox(l.box, face) {
			return false
		}
	}
	return true
}

func containsBox(outer, inner [4]float64) bool {
	return inner[0] >= outer[0] && inner[1] >= outer[1] && inner[0]+inner[2] <= outer[0]+outer[2] && inner[1]+inner[3] <= outer[1]+outer[3]
}

func intersectsBox(a, b [4]float64) bool {
	return a[0] < b[0]+b[2] && b[0] < a[0]+a[2] && a[1] < b[1]+b[3] && b[1] < a[1]+a[3]
}

func frameSize(d Document) (int, int) {
	w, h := d.Width, d.Height
	if w <= 0 {
		w = poster.FrameW
	}
	if h <= 0 {
		h = poster.FrameH
	}
	return w, h
}

func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
