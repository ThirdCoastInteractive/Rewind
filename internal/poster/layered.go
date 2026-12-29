package poster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/image/font"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	xdraw "golang.org/x/image/draw"

	"thirdcoast.systems/rewind/internal/observability"
)

// FrameProvider supplies a real source frame. Implementations should use the
// shared synchronous frame service; the poster renderer never invokes ffmpeg.
type FrameProvider interface {
	Grab(context.Context, string, float64, int) (image.Image, error)
}

// FaceProvider optionally supplies face observations for safe-zone validation.
type FaceProvider interface {
	Faces(context.Context, string, float64) ([]Face, error)
}

// SubjectMaskProvider optionally supplies a person mask aligned with the source
// frame. RenderSpec uses its alpha as the cutout when a frame mask is "subject".
type SubjectMaskProvider interface {
	SubjectMask(ctx context.Context, videoID string, t float64) (image.Image, error)
}

// Spec is a portable, layered thumbnail composition.
type Spec struct {
	Style    string `json:"style,omitempty"`
	Layout   string `json:"layout,omitempty"`
	Size     []int  `json:"size,omitempty"`
	Quality  int    `json:"quality,omitempty"`
	Video    string `json:"video,omitempty"`
	Override Style  `json:"override,omitempty"`
	// ResolvedStyle is populated by the owning service after resolving database presets.
	ResolvedStyle *Style          `json:"-"`
	Geometry      *Geometry       `json:"-"`
	Layers        []Layer         `json:"layers"`
	Extra         json.RawMessage `json:"-"`
	// SVGs loads a drawing at render time. Preview remarshals the spec, so the renderer sets this again.
	SVGs SVGReader `json:"-"`
	// Library loads plate and clipart PNGs. Preview remarshals the spec, so the renderer sets this again.
	Library LibraryReader `json:"-"`
	// Masks loads stored subject-mask PNGs. Render does not call a segmenter.
	Masks MaskReader `json:"-"`
}

// Layer is one frame, solid bar, text, or SVG sticker layer. Crop uses source
// corner coordinates [x0,y0,x1,y1]; Box uses output [x,y,w,h].
type Layer struct {
	Type      string     `json:"type"`
	Video     string     `json:"video,omitempty"`
	T         float64    `json:"t,omitempty"`
	Crop      []float64  `json:"crop,omitempty"`
	Box       []float64  `json:"box,omitempty"`
	Focus     []float64  `json:"focus,omitempty"`
	Fit       string     `json:"fit,omitempty"`
	Sat       float64    `json:"sat,omitempty"`
	Contrast  float64    `json:"contrast,omitempty"`
	Border    string     `json:"border,omitempty"`
	BorderW   float64    `json:"border_w,omitempty"`
	Role      string     `json:"role,omitempty"`
	Color     string     `json:"color,omitempty"`
	Words     []Word     `json:"words,omitempty"`
	XY        []float64  `json:"xy,omitempty"`
	Size      float64    `json:"size,omitempty"`
	Anchor    string     `json:"anchor,omitempty"`
	MaxW      float64    `json:"maxw,omitempty"`
	Effect    Style      `json:"effect,omitempty"`
	Place     *Placement `json:"place,omitempty"`
	CropFocus any        `json:"crop_focus,omitempty"`
	Rotate    float64    `json:"rotate,omitempty"`
	Vignette  bool       `json:"vignette,omitempty"`
	Shadow    *bool      `json:"shadow,omitempty"`
	// Mask is "", "face" (ellipse cutout), or "subject" (person mask).
	Mask string `json:"mask,omitempty"`
	// HeadScale 0 or 1 leaves the head alone. Bobble sizes are 1.15 to 2.4
	// about the chin, the bottom center of the face box.
	HeadScale float64 `json:"head_scale,omitempty"`
	// BodyScale 0 leaves the body alone. A set value is from 0.6 to 1.
	BodyScale float64 `json:"body_scale,omitempty"`
	// Pop is "", "sticker", "shout", or "float".
	Pop string `json:"pop,omitempty"`
	// FaceIndex nil selects the largest face that intersects this layer's box.
	// Otherwise it indexes FaceProvider.Faces.
	FaceIndex *int `json:"face_index,omitempty"`
	// SVGSource is the clipart library. freesvg is the only accepted source.
	SVGSource string `json:"svg_source,omitempty"`
	// SVGID is the library drawing id. The SVG file is not embedded in the spec.
	SVGID string `json:"svg_id,omitempty"`
	// LibraryVersionID pins one immutable plate or clipart version.
	LibraryVersionID string `json:"library_version_id,omitempty"`
	// Visible nil or true paints the layer. False skips it.
	Visible *bool `json:"visible,omitempty"`
	// Locked rejects geometry and mask edits until the layer is unlocked.
	Locked bool `json:"locked,omitempty"`
	// Group is an editor label. It does not change paint order.
	Group string `json:"group,omitempty"`
	// Provenance is "photo" or "generated". Frames are photographs.
	Provenance string `json:"provenance,omitempty"`
	// MaskAssetID is the stored subject-mask PNG. Render does not call a segmenter.
	MaskAssetID string `json:"mask_asset_id,omitempty"`
	// Opacity 0 means fully opaque. A value from 0 to 1 scales clipart alpha.
	Opacity float64 `json:"opacity,omitempty"`
}

// LibraryReader opens one immutable library PNG. The renderer does not fetch it.
type LibraryReader interface {
	Open(context.Context, string) (image.Image, error)
}

// MaskReader opens one stored subject-mask PNG.
type MaskReader interface {
	Open(context.Context, string) (image.Image, error)
}

// Word stores text and a style colour key (fill, fill2, box, or a colour).
type Word [2]*string

// Face is a detected source-frame face rectangle in source pixel coordinates.
type Face struct{ X, Y, W, H float64 }

// SafeZone describes whether a short thumbnail respects the safe area.
type SafeZone struct {
	OK       bool     `json:"ok"`
	Problems []string `json:"problems"`
}

// RenderResult contains encoded JPEG bytes and their selected quality.
type RenderResult struct {
	JPEG     []byte   `json:"-"`
	Width    int      `json:"width"`
	Height   int      `json:"height"`
	Quality  int      `json:"quality"`
	SafeZone SafeZone `json:"safe_zone"`
}

// RenderError identifies invalid specifications and renderable safe-zone failures.
type RenderError struct {
	Message  string
	SafeZone SafeZone
}

func (e *RenderError) Error() string { return e.Message }

// ParseSpec parses a JSON composition and preserves source coordinate arrays.
func ParseSpec(raw []byte) (Spec, error) {
	var s Spec
	if err := json.Unmarshal(raw, &s); err != nil {
		return Spec{}, err
	}
	// The early long-form fixtures predate explicit size and are 1280x720.
	if len(s.Size) == 0 {
		s.Size = []int{1280, 720}
	}
	return s, ValidateSpec(s)
}

// RepairSpecSources fills missing video IDs from an explicit timestamp map.
// It never guesses when a timestamp has no mapping.
func RepairSpecSources(s Spec, byTimestamp map[float64]string) (Spec, error) {
	for i := range s.Layers {
		l := &s.Layers[i]
		if l.Type != "frame" || strings.TrimSpace(l.Video) != "" {
			continue
		}
		if strings.TrimSpace(s.Video) != "" {
			continue
		}
		id := strings.TrimSpace(byTimestamp[l.T])
		if id == "" {
			return Spec{}, fmt.Errorf("layer %d: no source mapping for timestamp %.3f", i, l.T)
		}
		l.Video = id
	}
	return s, ValidateSpec(s)
}

// RepairSpecSourceAliases resolves declared source aliases and video IDs.
// A missing source remains an error rather than silently using another file.
func RepairSpecSourceAliases(s Spec, sources map[string]string) (Spec, error) {
	if len(sources) == 0 {
		return s, fmt.Errorf("source mapping is required")
	}
	if s.Video != "" {
		if id := strings.TrimSpace(sources[s.Video]); id != "" {
			s.Video = id
		}
	}
	for i := range s.Layers {
		l := &s.Layers[i]
		if l.Type != "frame" {
			continue
		}
		if l.Video != "" {
			if id := strings.TrimSpace(sources[l.Video]); id != "" {
				l.Video = id
			}
			continue
		}
		if s.Video != "" {
			continue
		}
		return Spec{}, fmt.Errorf("layer %d: no source mapping for frame timestamp %.3f", i, l.T)
	}
	return s, ValidateSpec(s)
}

// ConvertLegacySpec explicitly converts a legacy spec, mapping bgblur to an
// unblurred full-canvas source frame. This conversion is never implicit.
func ConvertLegacySpec(raw []byte, byTimestamp map[float64]string) (Spec, error) {
	var s Spec
	if err := json.Unmarshal(raw, &s); err != nil {
		return Spec{}, err
	}
	if len(s.Size) == 0 {
		s.Size = []int{1280, 720}
	}
	for i := range s.Layers {
		l := &s.Layers[i]
		if strings.EqualFold(l.Type, "bgblur") {
			l.Type = "frame"
			l.Box = []float64{0, 0, float64(s.Size[0]), float64(s.Size[1])}
			if len(l.Crop) == 0 {
				l.Crop = []float64{0, 0, 1920, 1080}
			}
		}
	}
	for i := range s.Layers {
		l := &s.Layers[i]
		if l.Type != "frame" || strings.TrimSpace(l.Video) != "" || strings.TrimSpace(s.Video) != "" {
			continue
		}
		id := strings.TrimSpace(byTimestamp[l.T])
		if id == "" {
			return Spec{}, fmt.Errorf("layer %d: no source mapping for timestamp %.3f", i, l.T)
		}
		l.Video = id
	}
	var err error
	s, err = ConsolidateLegacyFrames(s)
	if err != nil {
		return Spec{}, err
	}
	return s, ValidateSpec(s)
}

// ConsolidateLegacyFrames is an explicit compatibility conversion for old
// compositions with more than three frame layers. It can collapse duplicate
// source timestamps into one full-canvas base frame; distinct timestamps are
// retained, and the function errors if the three-frame cap still cannot hold.
func ConsolidateLegacyFrames(s Spec) (Spec, error) {
	count := 0
	for _, l := range s.Layers {
		if l.Type == "frame" {
			count++
		}
	}
	if count <= 3 {
		return s, nil
	}
	seen := map[string]bool{}
	out := make([]Layer, 0, len(s.Layers))
	consolidated := map[string]bool{}
	for _, l := range s.Layers {
		if l.Type != "frame" {
			out = append(out, l)
			continue
		}
		key := frameKey(l.Video, l.T)
		if seen[key] {
			continue
		}
		seen[key] = true
		dup := 0
		for _, x := range s.Layers {
			if x.Type == "frame" && frameKey(x.Video, x.T) == key {
				dup++
			}
		}
		if dup > 1 {
			l.Crop = []float64{0, 0, 1920, 1080}
			l.Box = []float64{0, 0, float64(s.Size[0]), float64(s.Size[1])}
			l.Fit = "cover"
			consolidated[key] = true
		}
		out = append(out, l)
	}
	s.Layers = out
	count = 0
	for _, l := range s.Layers {
		if l.Type == "frame" {
			count++
		}
	}
	if count > 3 {
		return Spec{}, fmt.Errorf("legacy composition has %d distinct frames; cannot consolidate to the three-frame cap", count)
	}
	return s, nil
}

// ValidateSpec checks bounds and rejects effects the thumbnail format forbids.
func ValidateSpec(s Spec) error {
	w, h, err := specDimensions(s)
	if err != nil {
		return err
	}
	frames, texts, svgs := 0, 0, 0
	if len(s.Layers) > 100 {
		return errors.New("at most 100 total layers are allowed")
	}
	if err := validateStyleBounds(s.Override); err != nil {
		return fmt.Errorf("override: %w", err)
	}
	for i, l := range s.Layers {
		switch strings.ToLower(l.Type) {
		case "frame":
			frames++
			if strings.EqualFold(l.Provenance, "generated") {
				return fmt.Errorf("layer %d: a frame is a photograph", i)
			}
		case "text":
			texts++
		case "bar":
		case "svg":
			svgs++
		case "plate", "clipart":
			if strings.TrimSpace(l.LibraryVersionID) == "" {
				return fmt.Errorf("layer %d: library_version_id is required", i)
			}
			if l.Provenance != "" && !strings.EqualFold(l.Provenance, "generated") {
				return fmt.Errorf("layer %d: plate and clipart are generated", i)
			}
			if strings.EqualFold(l.Type, "clipart") && len(l.Box) != 4 && l.Place == nil {
				return fmt.Errorf("layer %d: clipart requires box [x,y,w,h]", i)
			}
			if l.Opacity < 0 || l.Opacity > 1 {
				return fmt.Errorf("layer %d: opacity must be from 0 to 1", i)
			}
			if l.Rotate < -180 || l.Rotate > 180 {
				return fmt.Errorf("layer %d: rotate must be from -180 to 180", i)
			}
		default:
			if strings.EqualFold(l.Type, "bgblur") {
				return fmt.Errorf("layer %d: blur is not allowed", i)
			}
			return fmt.Errorf("layer %d: unsupported type %q", i, l.Type)
		}
		if l.Type == "frame" && (len(l.Box) != 4 && l.Place == nil || len(l.Crop) != 0 && len(l.Crop) != 4) {
			return fmt.Errorf("layer %d: frame requires box [x,y,w,h] and crop [x0,y0,x1,y1]", i)
		}
		if l.Type == "bar" && len(l.Box) != 4 && l.Place == nil {
			return fmt.Errorf("layer %d: bar requires box [x,y,w,h]", i)
		}
		if l.Type == "text" && (len(l.XY) != 2 && l.Place == nil || len(l.Words) == 0) {
			return fmt.Errorf("layer %d: text requires xy and words", i)
		}
		if strings.EqualFold(l.Type, "svg") {
			if err := validateSVGLayer(i, l); err != nil {
				return err
			}
		}
		if l.BorderW < 0 || l.Size < 0 || l.MaxW < 0 {
			return fmt.Errorf("layer %d: negative dimension", i)
		}
		if err := validateStyleBounds(l.Effect); err != nil {
			return fmt.Errorf("layer %d effect: %w", i, err)
		}
		if len(l.Words) > 20 {
			return fmt.Errorf("layer %d: at most 20 words are allowed", i)
		}
		for _, word := range l.Words {
			if word[0] != nil && len([]rune(*word[0])) > 200 {
				return fmt.Errorf("layer %d: text word exceeds 200 characters", i)
			}
		}
		for _, v := range append(append(append(append(append([]float64{}, l.Box...), l.Crop...), l.XY...), l.Focus...), []float64{l.T, l.Sat, l.Contrast, l.BorderW, l.Size, l.MaxW, l.Rotate, l.HeadScale, l.BodyScale}...) {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("layer %d: non-finite coordinate", i)
			}
		}
		if err := validateBobbleLayer(i, l); err != nil {
			return err
		}
		if l.T < 0 || l.Size > 1000 || l.MaxW > float64(w)*2 || l.BorderW > 100 {
			return fmt.Errorf("layer %d: out-of-range time or dimensions", i)
		}
		if len(l.Focus) > 0 && (len(l.Focus) != 2 || l.Focus[0] < 0 || l.Focus[0] > 1 || l.Focus[1] < 0 || l.Focus[1] > 1) {
			return fmt.Errorf("layer %d: focus must be two values from 0 to 1", i)
		}
		if len(l.Box) == 4 && (l.Box[2] <= 0 || l.Box[3] <= 0 || l.Box[2] > float64(w)*4 || l.Box[3] > float64(h)*4) {
			return fmt.Errorf("layer %d: invalid box dimensions", i)
		}
		if len(l.Crop) == 4 && (l.Crop[2] <= l.Crop[0] || l.Crop[3] <= l.Crop[1]) {
			return fmt.Errorf("layer %d: crop corners must increase", i)
		}
		if l.Place != nil {
			p := l.Place
			if p.Scale < 0 || p.Scale > 1 || p.Scale > 0 && p.Scale < .1 || p.Inset < -10000 || p.Inset > 10000 {
				return fmt.Errorf("layer %d: invalid placement scale or inset", i)
			}
			if p.Fit != "" && p.Fit != "cover" && p.Fit != "contain" {
				return fmt.Errorf("layer %d: invalid placement fit", i)
			}
		}
	}
	if frames > 3 {
		return fmt.Errorf("at most 3 frame layers are allowed")
	}
	if texts > 6 {
		return fmt.Errorf("at most 6 text layers are allowed")
	}
	if svgs > 8 {
		return errors.New("at most 8 svg layers are allowed")
	}
	_ = w
	_ = h
	return nil
}

func validateBobbleLayer(i int, l Layer) error {
	switch l.Mask {
	case "", "face", "subject":
	default:
		return fmt.Errorf("layer %d: unknown mask %q", i, l.Mask)
	}
	switch l.Pop {
	case "", "sticker", "shout", "float":
	default:
		return fmt.Errorf("layer %d: unknown pop %q", i, l.Pop)
	}
	if !headScaleAllowed(l.HeadScale) {
		return fmt.Errorf("layer %d: head_scale must be 0, 1, or from 1.15 to 2.4", i)
	}
	if !bodyScaleAllowed(l.BodyScale) {
		return fmt.Errorf("layer %d: body_scale must be 0 or from 0.6 to 1", i)
	}
	if l.FaceIndex != nil && *l.FaceIndex < 0 {
		return fmt.Errorf("layer %d: face_index out of range", i)
	}
	if l.Pop == "sticker" && (l.Rotate < -6 || l.Rotate > 8) {
		return fmt.Errorf("layer %d: rotate must be from -6 to 8", i)
	}
	return nil
}

func headScaleAllowed(v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return false
	}
	if v == 0 || v == 1 {
		return true
	}
	return v >= 1.15 && v <= 2.4
}

func bodyScaleAllowed(v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return false
	}
	if v == 0 {
		return true
	}
	return v >= 0.6 && v <= 1
}

func validateStyleBounds(s Style) error {
	for _, p := range []*float64{s.Size, s.FontSize} {
		if p != nil && (*p < 0 || *p > 1000 || math.IsNaN(*p) || math.IsInf(*p, 0)) {
			return errors.New("font size is out of range")
		}
	}
	if len(s.OutlineStack) > 6 {
		return errors.New("outline stack exceeds 6 strokes")
	}
	for _, o := range s.OutlineStack {
		if o.Width < 0 || o.Width > 100 || math.IsNaN(o.Width) || math.IsInf(o.Width, 0) {
			return errors.New("outline width is out of range")
		}
	}
	if s.Outline != nil && s.Outline.Width != nil && (*s.Outline.Width < 0 || *s.Outline.Width > 100) {
		return errors.New("outline width is out of range")
	}
	if s.Shadow != nil {
		for _, p := range []*float64{s.Shadow.DX, s.Shadow.DY} {
			if p != nil && (*p < -64 || *p > 64 || math.IsNaN(*p) || math.IsInf(*p, 0)) {
				return errors.New("shadow offset is out of range")
			}
		}
		if s.Shadow.Opacity != nil && (*s.Shadow.Opacity < 0 || *s.Shadow.Opacity > 255) {
			return errors.New("shadow opacity is out of range")
		}
	}
	return nil
}

// ValidateStyle checks a resolved database or built-in style before it is
// merged into a thumbnail spec.
func ValidateStyle(s Style) error { return validateStyleBounds(s) }

func specDimensions(s Spec) (int, int, error) {
	if len(s.Size) != 2 {
		return 0, 0, errors.New("size must be [width,height]")
	}
	w, h := s.Size[0], s.Size[1]
	if !(w == 1280 && h == 720 || w == 1920 && h == 1080 || w == 1080 && h == 1920) {
		return 0, 0, fmt.Errorf("unsupported thumbnail size %dx%d", w, h)
	}
	return w, h, nil
}

// RenderSpec paints layers in order and encodes a bounded JPEG. If faces are
// needed for short safe-zone checks, the provider may also implement FaceProvider.
func RenderSpec(ctx context.Context, s Spec, provider FrameProvider, force bool) (RenderResult, error) {
	return renderSpec(ctx, s, provider, force, 0)
}

// RenderSpecPreview keeps the target layout checks and encodes only the preview-sized image.
func RenderSpecPreview(ctx context.Context, s Spec, provider FrameProvider, width int) (RenderResult, error) {
	if width < 1 || width > 640 {
		return RenderResult{}, errors.New("preview width must be 1..640")
	}
	return renderSpec(ctx, s, provider, true, width)
}

func renderSpec(ctx context.Context, s Spec, provider FrameProvider, force bool, previewWidth int) (out RenderResult, err error) {
	ctx, end := observability.Start(ctx, "poster.render", attribute.Int("poster.layers", len(s.Layers)))
	defer func() { end(err) }()
	if err := ResolveSpecPlacements(&s); err != nil {
		return RenderResult{}, err
	}
	if err := ValidateSpec(s); err != nil {
		return RenderResult{}, err
	}
	if provider == nil && hasFrameLayer(s) {
		return RenderResult{}, errors.New("frame provider is required")
	}
	w, h, _ := specDimensions(s)
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.NRGBA{17, 17, 17, 255}
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	// Thumbnail output supports only hard-edge offsets; soft legacy effects are disabled.
	style := defaultThumbnailTextStyle(s)
	sourceFrames := map[string]image.Image{}
	for i, l := range s.Layers {
		if !layerShown(l) {
			continue
		}
		switch l.Type {
		case "frame":
			vid := strings.TrimSpace(l.Video)
			if vid == "" {
				vid = strings.TrimSpace(s.Video)
			}
			if vid == "" {
				return RenderResult{}, fmt.Errorf("layer %d: source video is required", i)
			}
			im, err := provider.Grab(ctx, vid, l.T, 1920)
			if err != nil {
				return RenderResult{}, fmt.Errorf("layer %d frame: %w", i, err)
			}
			if im == nil {
				return RenderResult{}, fmt.Errorf("layer %d frame: empty image", i)
			}
			sourceFrames[frameKey(vid, l.T)] = im
			r := rect(l.Box)
			if r.Empty() {
				continue
			}
			crop := l.Crop
			if l.CropFocus != nil {
				mode, values, e := cropFocusValues(l.CropFocus)
				if e != nil {
					return RenderResult{}, fmt.Errorf("layer %d crop_focus: %w", i, e)
				}
				var face *Face
				if mode == "face" {
					fp, ok := provider.(FaceProvider)
					if !ok {
						return RenderResult{}, fmt.Errorf("layer %d crop_focus face: face detection unavailable", i)
					}
					faces, e := fp.Faces(ctx, vid, l.T)
					if e != nil {
						return RenderResult{}, fmt.Errorf("layer %d crop_focus face: %w", i, e)
					}
					for j := range faces {
						if faces[j].W > 0 && faces[j].H > 0 && (face == nil || faces[j].W*faces[j].H > face.W*face.H) {
							f := faces[j]
							face = &f
						}
					}
					if face == nil {
						return RenderResult{}, fmt.Errorf("layer %d crop_focus face: %w", i, ErrNoStoredFaceObservation)
					}
				}
				crop = cropForFocus(im.Bounds(), l.Box, mode, values, face)
			}
			src := cropCorners(im, crop)
			fx, fy := focus(l.Focus)
			out := fitImage(src, r.Dx(), r.Dy(), fx, fy, l.Fit)
			// Frames are photographs. Grade, vignette, card shadow, and a
			// rectangular border are not applied. A colored rim paints only
			// outside the subject alpha.
			if err := paintPhotographicFrame(ctx, canvas, out, r, l, crop, im, provider, vid, s.Masks); err != nil {
				return RenderResult{}, fmt.Errorf("layer %d: %w", i, err)
			}
		case "plate":
			plate, err := openLibrary(ctx, s, l)
			if err != nil {
				return RenderResult{}, fmt.Errorf("layer %d: %w", i, err)
			}
			paintPlate(canvas, plate)
		case "clipart":
			piece, err := openLibrary(ctx, s, l)
			if err != nil {
				return RenderResult{}, fmt.Errorf("layer %d: %w", i, err)
			}
			paintClipart(canvas, piece, l)
		case "bar":
			c := l.Color
			if c == "" || c == "accent" {
				c = styleAccent(style)
			}
			draw.Draw(canvas, rect(l.Box).Intersect(canvas.Bounds()), image.NewUniform(parseHex(c, color.NRGBA{255, 196, 0, 255})), image.Point{}, draw.Over)
		case "text":
			textImg, err := renderTextLayer(l, style)
			if err != nil {
				return RenderResult{}, fmt.Errorf("layer %d text: %w", i, err)
			}
			x, y := int(l.XY[0]), int(l.XY[1])
			switch l.Anchor {
			case "center":
				x -= textImg.Bounds().Dx() / 2
			case "right":
				x -= textImg.Bounds().Dx()
			}
			textBounds := image.Rect(x, y, x+textImg.Bounds().Dx(), y+textImg.Bounds().Dy())
			if problems := textBoundsProblems(textBounds, i, w, h); len(problems) > 0 {
				zone := SafeZone{OK: false, Problems: problems}
				return RenderResult{}, &RenderError{Message: "thumbnail text overflow: " + strings.Join(problems, "; "), SafeZone: zone}
			}
			if w == 1080 && h == 1920 {
				if problems := portraitTextSafeZoneProblems(textBounds, i); len(problems) > 0 {
					zone := SafeZone{OK: false, Problems: problems}
					return RenderResult{}, &RenderError{Message: "thumbnail text overflow: " + strings.Join(problems, "; "), SafeZone: zone}
				}
			}
			draw.Draw(canvas, image.Rect(x, y, x+textImg.Bounds().Dx(), y+textImg.Bounds().Dy()), textImg, textImg.Bounds().Min, draw.Over)
		case "svg":
			if err := paintSVGLayer(ctx, canvas, s, i, l); err != nil {
				return RenderResult{}, err
			}
		}
	}
	safe := SafeZone{OK: true, Problems: []string{}}
	if w == 1080 && h == 1920 {
		safe = CheckSafeZone(s, nil)
		if fp, ok := provider.(FaceProvider); ok {
			var outputFaces []Face
			for _, l := range s.Layers {
				if l.Type == "frame" && layerShown(l) {
					vid := l.Video
					if vid == "" {
						vid = s.Video
					}
					fs, e := fp.Faces(ctx, vid, l.T)
					if e != nil {
						safe.Problems = append(safe.Problems, "face detection unavailable for "+vid)
						safe.OK = false
						continue
					}
					for _, face := range fs {
						mapped, ok := mapFaceToOutput(l, face, sourceFrames[frameKey(vid, l.T)])
						if ok {
							outputFaces = append(outputFaces, mapped)
						}
					}
				}
			}
			safe = mergeSafe(safe, CheckSafeZone(s, outputFaces))
		}
		if !safe.OK && !force {
			message := "thumbnail is outside the safe zone"
			if len(safe.Problems) > 0 {
				message += ": " + strings.Join(safe.Problems, "; ")
			}
			return RenderResult{}, &RenderError{Message: message, SafeZone: safe}
		}
	}
	if previewWidth > 0 {
		previewHeight := max(1, h*previewWidth/w)
		preview := image.NewRGBA(image.Rect(0, 0, previewWidth, previewHeight))
		xdraw.CatmullRom.Scale(preview, preview.Bounds(), canvas, canvas.Bounds(), draw.Over, nil)
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, preview, &jpeg.Options{Quality: 82}); err != nil {
			return RenderResult{}, err
		}
		return RenderResult{JPEG: encoded.Bytes(), Width: previewWidth, Height: previewHeight, Quality: 82, SafeZone: safe}, nil
	}
	data, quality, err := EncodeJPEG(canvas, 90)
	if err != nil {
		return RenderResult{}, err
	}
	return RenderResult{JPEG: data, Width: w, Height: h, Quality: quality, SafeZone: safe}, nil
}

func hasFrameLayer(s Spec) bool {
	for _, l := range s.Layers {
		if l.Type == "frame" {
			return true
		}
	}
	return false
}

// EncodeJPEG tries quality 90 (or the supplied start) down by five to 70.
func EncodeJPEG(img image.Image, start int) ([]byte, int, error) {
	if img == nil {
		return nil, 0, errNilImage
	}
	_ = start // The publishing contract always starts at quality 90.
	start = 90
	for q := start; q >= 70; q -= 5 {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, 0, err
		}
		if b.Len() < 2_000_000 {
			return b.Bytes(), q, nil
		}
	}
	return nil, 0, errors.New("thumbnail exceeds 2000000 bytes at quality 70")
}

func rect(a []float64) image.Rectangle {
	if len(a) != 4 {
		return image.Rectangle{}
	}
	return image.Rect(int(math.Round(a[0])), int(math.Round(a[1])), int(math.Round(a[0]+a[2])), int(math.Round(a[1]+a[3])))
}

// CropBounds maps the poster's 1920x1080 source coordinates to a decoded frame.
func CropBounds(b image.Rectangle, a []float64) image.Rectangle {
	if len(a) != 4 {
		return b
	}
	sx := float64(b.Dx()) / 1920
	sy := float64(b.Dy()) / 1080
	r := image.Rect(b.Min.X+int(a[0]*sx), b.Min.Y+int(a[1]*sy), b.Min.X+int(a[2]*sx), b.Min.Y+int(a[3]*sy)).Intersect(b)
	if r.Empty() {
		return b
	}
	return r
}

func cropCorners(img image.Image, a []float64) image.Image {
	r := CropBounds(img.Bounds(), a)
	if r == img.Bounds() {
		return img
	}
	if s, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return s.SubImage(r)
	}
	d := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(d, d.Bounds(), img, r.Min, draw.Src)
	return d
}
func cropFocusValues(v any) (string, []float64, error) {
	switch x := v.(type) {
	case string:
		if x == "face" || x == "center" {
			return x, nil, nil
		}
	case []any:
		if len(x) == 2 {
			a, aok := x[0].(float64)
			b, bok := x[1].(float64)
			if aok && bok && a >= 0 && a <= 1 && b >= 0 && b <= 1 {
				return "point", []float64{a, b}, nil
			}
		}
	case []float64:
		if len(x) == 2 && x[0] >= 0 && x[0] <= 1 && x[1] >= 0 && x[1] <= 1 {
			return "point", x, nil
		}
	}
	return "", nil, errors.New("must be face, center, or [fx,fy]")
}
func cropForFocus(b image.Rectangle, box []float64, mode string, values []float64, face *Face) []float64 {
	iw, ih := float64(b.Dx()), float64(b.Dy())
	if len(box) != 4 || box[2] <= 0 || box[3] <= 0 {
		return []float64{0, 0, 1920, 1080}
	}
	sx, sy := iw/1920, ih/1080
	ar := box[2] / box[3]
	cw, ch := iw, ih
	if cw/ch > ar {
		cw = ch * ar
	} else {
		ch = cw / ar
	}
	cx, cy := iw/2, ih/2
	if mode == "point" && len(values) == 2 {
		cx, cy = values[0]*iw, values[1]*ih
	}
	if mode == "face" && face != nil {
		cx, cy = (face.X+face.W/2)*sx, (face.Y+face.H/2)*sy
	}
	if mode == "face" {
		cw *= .82
		ch *= .82
	}
	x0, y0 := math.Max(0, math.Min(iw-cw, cx-cw/2)), math.Max(0, math.Min(ih-ch, cy-ch/2))
	return []float64{x0 / sx, y0 / sy, (x0 + cw) / sx, (y0 + ch) / sy}
}

// FramedSourceBounds describes the visible region in the poster's source
// coordinates, independent of canvas position and output scale. Face-focused
// crops use a representative centered face until the renderer loads detections.
func FramedSourceBounds(l Layer) (bounds image.Rectangle, followsFace bool) {
	source := image.Rect(0, 0, 1920, 1080)
	crop := l.Crop
	if mode, values, err := cropFocusValues(l.CropFocus); err == nil {
		crop = cropForFocus(source, l.Box, mode, values, nil)
		followsFace = mode == "face"
	}
	bounds = CropBounds(source, crop)
	if l.Fit == "contain" || len(l.Box) != 4 || l.Box[2] <= 0 || l.Box[3] <= 0 {
		return bounds, followsFace
	}
	// Cover fit trims excess width or height according to the focus point.
	fx, fy := focus(l.Focus)
	w, h := float64(bounds.Dx()), float64(bounds.Dy())
	ratio := l.Box[2] / l.Box[3]
	cw, ch := min(w, h*ratio), min(h, w/ratio)
	x, y := float64(bounds.Min.X)+(w-cw)*fx, float64(bounds.Min.Y)+(h-ch)*fy
	return image.Rect(int(math.Round(x)), int(math.Round(y)), int(math.Round(x+cw)), int(math.Round(y+ch))), followsFace
}
func focus(a []float64) (float64, float64) {
	if len(a) != 2 {
		return .5, .4
	}
	return clamp01(a[0]), clamp01(a[1])
}
func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
func fitImage(src image.Image, w, h int, fx, fy float64, fit string) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	if src == nil || w <= 0 || h <= 0 {
		return out
	}
	b := src.Bounds()
	scale := math.Max(float64(w)/float64(b.Dx()), float64(h)/float64(b.Dy()))
	if fit == "contain" {
		scale = math.Min(float64(w)/float64(b.Dx()), float64(h)/float64(b.Dy()))
	}
	sw, sh := int(math.Ceil(float64(b.Dx())*scale)), int(math.Ceil(float64(b.Dy())*scale))
	tmp := image.NewRGBA(image.Rect(0, 0, sw, sh))
	xdraw.CatmullRom.Scale(tmp, tmp.Bounds(), src, b, xdraw.Src, nil)
	x := int(float64(sw-w) * fx)
	y := int(float64(sh-h) * fy)
	if fit == "contain" {
		x = -(w - sw) / 2
		y = -(h - sh) / 2
	}
	sx0, sy0 := max(0, x), max(0, y)
	dx0, dy0 := max(0, -x), max(0, -y)
	cw, ch := min(sw-sx0, w-dx0), min(sh-sy0, h-dy0)
	if cw > 0 && ch > 0 {
		draw.Draw(out, image.Rect(dx0, dy0, dx0+cw, dy0+ch), tmp, image.Pt(sx0, sy0), draw.Over)
	}
	return out
}
func adjustImage(img *image.RGBA, sat, contrast float64) {
	if sat == 0 {
		sat = 1
	}
	if contrast == 0 {
		contrast = 1
	}
	for i := 0; i < len(img.Pix); i += 4 {
		r, g, b := float64(img.Pix[i]), float64(img.Pix[i+1]), float64(img.Pix[i+2])
		y := .299*r + .587*g + .114*b
		r = y + (r-y)*sat
		g = y + (g-y)*sat
		b = y + (b-y)*sat
		img.Pix[i] = byte(math.Max(0, math.Min(255, (r-128)*contrast+128)))
		img.Pix[i+1] = byte(math.Max(0, math.Min(255, (g-128)*contrast+128)))
		img.Pix[i+2] = byte(math.Max(0, math.Min(255, (b-128)*contrast+128)))
	}
}
func parseHex(s string, f color.NRGBA) color.NRGBA { c := parseColor(s, f); return c }
func paintBorder(dst *image.RGBA, r image.Rectangle, w int, c color.NRGBA) {
	if w < 1 {
		return
	}
	for i := 0; i < w; i++ {
		draw.Draw(dst, image.Rect(r.Min.X+i, r.Min.Y+i, r.Max.X-i, r.Min.Y+i+1), image.NewUniform(c), image.Point{}, draw.Over)
		draw.Draw(dst, image.Rect(r.Min.X+i, r.Max.Y-i-1, r.Max.X-i, r.Max.Y-i), image.NewUniform(c), image.Point{}, draw.Over)
		draw.Draw(dst, image.Rect(r.Min.X+i, r.Min.Y+i, r.Min.X+i+1, r.Max.Y-i), image.NewUniform(c), image.Point{}, draw.Over)
		draw.Draw(dst, image.Rect(r.Max.X-i-1, r.Min.Y+i, r.Max.X-i, r.Max.Y-i), image.NewUniform(c), image.Point{}, draw.Over)
	}
}

func resolvePresetStyle(key string, over Style) Style {
	defaultSize := 150.0
	fill, fill2, accent := "#FFFFFF", "#FFD400", "#FFD400"
	outline := []OutlineStroke{{"#000000", 14}}
	s := Style{Name: "Anton", Font: "Anton", FontSize: &defaultSize, Size: &defaultSize, Fill: &Fill{Top: &fill}, Fill2: &fill2, Accent: &accent, OutlineStack: outline}
	chain := map[string]Style{}
	kinofill2, red, jerfill, white, lemon := "#FF2A2A", "#FF2A2A", "#FFE14D", "#FFFFFF", "#FFF200"
	chain["kino"] = Style{Inherits: "default", Fill2: &kinofill2, Accent: &red, OutlineStack: []OutlineStroke{{"#000000", 16}, {"#FF2A2A", 6}}}
	jerAccent := "#FFB000"
	chain["kino.jer"] = Style{Inherits: "kino", Fill: &Fill{Top: &jerfill}, Fill2: &white, Accent: &jerAccent, OutlineStack: []OutlineStroke{{"#000000", 18}, {"#B30000", 7}}, Gradient: []string{"#FFF27A", "#FF9F1A"}}
	chain["lemonparty"] = Style{Inherits: "default", Font: "Bebas Neue", Name: "Bebas Neue", Fill: &Fill{Top: &lemon}, Fill2: &white, Accent: &lemon, OutlineStack: []OutlineStroke{{"#000000", 14}}}
	if key != "" && key != "default" {
		seen := map[string]bool{}
		presets := []Style{}
		cur := key
		for cur != "" && !seen[cur] {
			seen[cur] = true
			p, ok := chain[cur]
			if !ok {
				break
			}
			presets = append(presets, p)
			cur = p.Inherits
		}
		for i := len(presets) - 1; i >= 0; i-- {
			s = MergeStyles(s, presets[i])
		}
	}
	return MergeStyles(s, over)
}

// BuiltinStyle returns a fully inherited built-in preset. Unknown keys are
// reported with ok=false so the service can distinguish custom DB presets.
func BuiltinStyle(key string) (Style, bool) {
	switch key {
	case "", "default", "kino", "kino.jer", "lemonparty":
		return resolvePresetStyle(key, Style{}), true
	default:
		return Style{}, false
	}
}

func styleAccent(s Style) string {
	if s.Accent != nil {
		return *s.Accent
	}
	return "#FFD400"
}

func fitTextSize(words []string, s *Style, maxw float64) {
	if s == nil || s.FontSize == nil || maxw <= 0 {
		return
	}
	for i := 0; i < 80; i++ {
		typed := make([]Word, len(words))
		for j, w := range words {
			typed[j][0] = &w
		}
		painted, e := renderLayerText(words, typed, *s)
		if e != nil {
			return
		}
		if float64(painted.Bounds().Dx()) <= maxw {
			return
		}
		n := *s.FontSize * .94
		if n < 8 {
			n = 8
		}
		if n == *s.FontSize {
			return
		}
		s.FontSize = &n
		if n <= 8 {
			return
		}
	}
}

// FitTextSize returns the renderer's final font size for the supplied words and width cap.
func FitTextSize(words []string, style Style, maxw float64) float64 {
	if style.FontSize == nil {
		size := 150.0
		style.FontSize = &size
	} else {
		size := *style.FontSize
		style.FontSize = &size
	}
	fitTextSize(words, &style, maxw)
	return *style.FontSize
}

func renderLayerText(words []string, typed []Word, s Style) (*image.RGBA, error) {
	return renderLayerTextWrapped(words, typed, s, 0)
}

func renderLayerTextWrapped(words []string, typed []Word, s Style, maxWidth float64) (*image.RGBA, error) {
	if len(words) == 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
	}
	if s.Shadow != nil && s.Shadow.Blur != nil && *s.Shadow.Blur > 0 {
		return nil, fmt.Errorf("thumbnail shadow blur is unsupported; set blur to 0")
	}
	size := 150.0
	if s.FontSize != nil {
		size = *s.FontSize
	}
	if len(s.OutlineStack) > 0 {
		s.OutlineStack = append([]OutlineStroke(nil), s.OutlineStack...)
		base := 150.0
		if s.Size != nil && *s.Size > 0 {
			base = *s.Size
		}
		ratio := size / base
		if ratio < .45 {
			ratio = .45
		}
		if ratio > 1.6 {
			ratio = 1.6
		}
		for i := range s.OutlineStack {
			s.OutlineStack[i].Width = math.Max(2, s.OutlineStack[i].Width*ratio)
		}
	}
	face, e := openFace(s)
	if e != nil {
		return nil, e
	}
	if c, ok := face.(interface{ Close() error }); ok {
		defer c.Close()
	}
	metrics := face.Metrics()
	height := max(1, metrics.Ascent.Ceil()+metrics.Descent.Ceil())
	drawer := font.Drawer{Face: face}
	gap := int(size * .18)
	parts := make([]*image.RGBA, len(words))
	tops := make([]int, len(words))
	for i, word := range words {
		ws := []string{word}
		st := s
		st.Rotation = nil
		if i < len(typed) && typed[i][1] != nil {
			key := *typed[i][1]
			switch key {
			case "fill2":
				if s.Fill2 != nil {
					st.Fill = &Fill{Top: s.Fill2}
				}
			case "box":
				if s.HighlightBox != nil {
					ix := 0
					st.Highlight = &Highlight{Word: &ix, Color: &s.HighlightBox.Color, Pad: append([]float64(nil), s.HighlightBox.Pad...)}
				}
			case "accent":
				accent := styleAccent(s)
				st.Fill = &Fill{Top: &accent}
			default:
				if strings.HasPrefix(key, "#") {
					st.Fill = &Fill{Top: &key}
				}
			}
		}
		// Resolve effects first: a per-word highlight box may need more
		// padding than the base style, and must not be clipped by the scratch.
		pad := drawWordsPadding(st)
		adv := max(1, drawer.MeasureString(word).Ceil())
		left, right, top, bottom := faceInkOverhang(face, ws, metrics.Ascent.Ceil(), metrics.Descent.Ceil())
		tmp := image.NewRGBA(image.Rect(0, 0, adv+pad*2+left+right, height+pad*2+top+bottom))
		if err := DrawWords(tmp, ws, st); err != nil {
			return nil, err
		}
		parts[i], tops[i] = cropAlphaOffset(tmp)
	}
	type wordPosition struct{ x, y, line int }
	positions := make([]wordPosition, len(parts))
	lineWidths, lineHeights := []int{0}, []int{0}
	line := 0
	for i, part := range parts {
		partWidth := part.Bounds().Dx()
		if lineWidths[line] > 0 {
			candidate := lineWidths[line] + gap + partWidth
			if maxWidth > 0 && float64(candidate) > maxWidth {
				lineWidths = append(lineWidths, 0)
				lineHeights = append(lineHeights, 0)
				line++
			} else {
				lineWidths[line] += gap
			}
		}
		positions[i] = wordPosition{x: lineWidths[line], y: tops[i], line: line}
		lineWidths[line] += partWidth
		lineHeights[line] = max(lineHeights[line], tops[i]+part.Bounds().Dy())
	}
	width, outHeight := 1, 1
	lineY := make([]int, len(lineWidths))
	for i := range lineWidths {
		width = max(width, lineWidths[i])
		if i > 0 {
			lineY[i] = lineY[i-1] + lineHeights[i-1] + gap
		}
		outHeight = max(outHeight, lineY[i]+lineHeights[i])
	}
	out := image.NewRGBA(image.Rect(0, 0, width, outHeight))
	for i, p := range parts {
		y := lineY[positions[i].line] + positions[i].y
		draw.Draw(out, image.Rect(positions[i].x, y, positions[i].x+p.Bounds().Dx(), y+p.Bounds().Dy()), p, p.Bounds().Min, draw.Over)
	}
	if s.Rotation != nil && *s.Rotation != 0 {
		out = rotateRGBA(out, *s.Rotation)
	}
	return cropAlpha(out), nil
}
func cropAlpha(img *image.RGBA) *image.RGBA {
	out, _ := cropAlphaOffset(img)
	return out
}
func cropAlphaOffset(img *image.RGBA) (*image.RGBA, int) {
	b := img.Bounds()
	minX, minY, maxX, maxY := b.Max.X, b.Max.Y, b.Min.X, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.RGBAAt(x, y).A > 0 {
				minX = min(minX, x)
				minY = min(minY, y)
				maxX = max(maxX, x)
				maxY = max(maxY, y)
			}
		}
	}
	if maxX < minX || maxY < minY {
		return image.NewRGBA(image.Rect(0, 0, 1, 1)), 0
	}
	r := image.Rect(minX, minY, maxX+1, maxY+1)
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return out, r.Min.Y
}

// CheckSafeZone checks text and bordered boxes against the approved 9:16 area.
func CheckSafeZone(s Spec, faces []Face) SafeZone {
	z := SafeZone{OK: true, Problems: []string{}}
	w, h, err := specDimensions(s)
	if err != nil {
		return z
	}
	for i, l := range s.Layers {
		if l.Type == "text" {
			r, boundsErr := renderedTextBounds(s, l)
			if boundsErr != nil {
				z.Problems = append(z.Problems, fmt.Sprintf("text layer %d bounds unavailable: %v", i, boundsErr))
				continue
			}
			z.Problems = append(z.Problems, textBoundsProblems(r, i, w, h)...)
			if w == 1080 && h == 1920 {
				z.Problems = append(z.Problems, portraitTextSafeZoneProblems(r, i)...)
			}
		}
		if w == 1080 && h == 1920 && l.Type == "frame" && l.Border != "" && len(l.Box) == 4 {
			r := rect(l.Box)
			if float64(r.Max.X) > 955 || float64(r.Min.Y) < 150 || float64(r.Max.Y) > 1445 {
				z.Problems = append(z.Problems, fmt.Sprintf("bordered frame out: layer %d", i))
			}
		}
	}
	for i, f := range faces {
		if w != 1080 || h != 1920 {
			break
		}
		if f.W < 50 {
			continue
		}
		inside := false
		for _, l := range s.Layers {
			if l.Type == "frame" && l.Border != "" && len(l.Box) == 4 {
				r := rect(l.Box)
				if f.X+f.W/2 >= float64(r.Min.X) && f.X+f.W/2 <= float64(r.Max.X) && f.Y+f.H/2 >= float64(r.Min.Y) && f.Y+f.H/2 <= float64(r.Max.Y) {
					inside = true
					break
				}
			}
		}
		cx, cy := f.X+f.W/2, f.Y+f.H/2
		if !inside && (cx > 950 || cy < 154 || cy > 1440) {
			z.Problems = append(z.Problems, fmt.Sprintf("face out: face %d", i))
		}
		if !inside {
			for j, l := range s.Layers {
				if l.Type == "text" && len(l.XY) >= 2 {
					fr := image.Rect(int(math.Floor(f.X)), int(math.Floor(f.Y)), int(math.Ceil(f.X+f.W)), int(math.Ceil(f.Y+f.H)))
					if !fr.Intersect(textOutputRect(s, l)).Empty() {
						z.Problems = append(z.Problems, fmt.Sprintf("face overlaps text: face %d layer %d", i, j))
					}
				}
			}
		}
	}
	z.OK = len(z.Problems) == 0
	return z
}
func estimateWordsWidth(s Spec, l Layer) float64 {
	words := make([]string, len(l.Words))
	for i, w := range l.Words {
		if w[0] != nil {
			words[i] = *w[0]
		}
	}
	st := resolvePresetStyle(s.Style, Style{})
	if s.ResolvedStyle != nil {
		st = MergeStyles(st, *s.ResolvedStyle)
	}
	st = MergeStyles(st, s.Override)
	st = MergeStyles(st, l.Effect)
	if l.Size > 0 {
		n := l.Size
		st.FontSize = &n
	} else if st.FontSize == nil {
		n := 150.0
		st.FontSize = &n
	}
	if l.MaxW > 0 {
		fitTextSize(words, &st, l.MaxW)
	}
	face, err := openFace(st)
	if err != nil {
		return 44
	}
	width := (&font.Drawer{Face: face}).MeasureString(strings.Join(words, " ")).Ceil()
	if c, ok := face.(interface{ Close() error }); ok {
		_ = c.Close()
	}
	return float64(width + 44)
}
func textOutputRect(s Spec, l Layer) image.Rectangle {
	r, _ := renderedTextBounds(s, l)
	return r
}

func defaultThumbnailTextStyle(s Spec) Style {
	style := resolvePresetStyle(s.Style, Style{})
	if s.ResolvedStyle != nil {
		style = MergeStyles(style, *s.ResolvedStyle)
	}
	style = MergeStyles(style, s.Override)
	return style
}

func thumbnailLayerTextStyle(base Style, l Layer) Style {
	style := MergeStyles(base, l.Effect)
	if len(style.Gradient) > 1 {
		top, bottom := style.Gradient[0], style.Gradient[1]
		style.Fill = &Fill{Top: &top, Bottom: &bottom}
	}
	if l.Effect.Rotation != nil {
		style.Rotation = l.Effect.Rotation
	}
	if l.Size > 0 {
		size := l.Size
		style.FontSize = &size
	}
	return style
}

func renderTextLayer(l Layer, base Style) (*image.RGBA, error) {
	words := make([]string, len(l.Words))
	for i, word := range l.Words {
		if word[0] != nil {
			words[i] = *word[0]
		}
	}
	return renderLayerTextWrapped(words, l.Words, thumbnailLayerTextStyle(base, l), l.MaxW)
}

func renderedTextBounds(s Spec, l Layer) (image.Rectangle, error) {
	if len(l.XY) != 2 {
		return image.Rectangle{}, fmt.Errorf("text position is unavailable")
	}
	img, err := renderTextLayer(l, defaultThumbnailTextStyle(s))
	if err != nil {
		return image.Rectangle{}, err
	}
	x, y := int(l.XY[0]), int(l.XY[1])
	switch l.Anchor {
	case "center":
		x -= img.Bounds().Dx() / 2
	case "right":
		x -= img.Bounds().Dx()
	}
	return image.Rect(x, y, x+img.Bounds().Dx(), y+img.Bounds().Dy()), nil
}

func textBoundsProblems(r image.Rectangle, layer, width, height int) []string {
	var problems []string
	add := func(edge string, pixels int) {
		if pixels > 0 {
			problems = append(problems, fmt.Sprintf("text layer %d exceeds canvas %s by %d px", layer, edge, pixels))
		}
	}
	add("left", -r.Min.X)
	add("right", r.Max.X-width)
	add("top", -r.Min.Y)
	add("bottom", r.Max.Y-height)
	return problems
}

func portraitTextSafeZoneProblems(r image.Rectangle, layer int) []string {
	var problems []string
	add := func(edge string, pixels int) {
		if pixels > 0 {
			problems = append(problems, fmt.Sprintf("text layer %d crosses portrait safe-zone %s by %d px", layer, edge, pixels))
		}
	}
	add("left", -r.Min.X)
	add("right", r.Max.X-955)
	add("top", 150-r.Min.Y)
	add("bottom", r.Max.Y-1445)
	return problems
}

// RepairSafeZone is an explicit editor action that moves text and bordered
// boxes into the approved short safe area; it returns an error if face overlap
// cannot be resolved without changing text content or frame size.
func RepairSafeZone(s Spec, faces []Face) (Spec, error) {
	if len(s.Size) != 2 || s.Size[0] != 1080 || s.Size[1] != 1920 {
		return s, errors.New("safe-zone repair applies only to 1080x1920 specs")
	}
	for i := range s.Layers {
		l := &s.Layers[i]
		if l.Type == "frame" && l.Border != "" && len(l.Box) == 4 {
			if l.Box[2] > 955 {
				scale := 955 / l.Box[2]
				l.Box[2] = 955
				l.Box[3] *= scale
			}
			if l.Box[0] < 0 {
				l.Box[0] = 0
			}
			if l.Box[0]+l.Box[2] > 955 {
				l.Box[0] = 955 - l.Box[2]
			}
			if l.Box[1] < 150 {
				l.Box[1] = 150
			}
			if l.Box[1]+l.Box[3] > 1445 {
				l.Box[1] = 1445 - l.Box[3]
			}
		}
	}
	for i := range s.Layers {
		l := &s.Layers[i]
		if l.Type != "text" || len(l.XY) != 2 {
			continue
		}
		if estimateWordsWidth(s, *l) > 950 {
			style := thumbnailLayerTextStyle(defaultThumbnailTextStyle(s), *l)
			words := make([]string, len(l.Words))
			for j, word := range l.Words {
				if word[0] != nil {
					words[j] = *word[0]
				}
			}
			fitTextSize(words, &style, 940)
			if style.FontSize != nil {
				l.Size = *style.FontSize
			}
		}
		r := textOutputRect(s, *l)
		dx, dy := 0, 0
		if r.Min.X < 0 {
			dx = -r.Min.X
		}
		if r.Max.X > 955 {
			dx = 955 - r.Max.X
		}
		if r.Min.Y < 150 {
			dy = 150 - r.Min.Y
		}
		if r.Max.Y > 1445 {
			dy = 1445 - r.Max.Y
		}
		l.XY[0] += float64(dx)
		l.XY[1] += float64(dy)
		fixed := textOutputRect(s, *l)
		if fixed.Min.X < 0 {
			l.XY[0] += float64(-fixed.Min.X)
		}
		fixed = textOutputRect(s, *l)
		if fixed.Max.X > 955 {
			l.XY[0] -= float64(fixed.Max.X - 955)
		}
		if l.Anchor == "center" || l.Anchor == "right" { /* xy denotes alignment point, offset remains translation invariant */
		}
		for _, f := range faces {
			if f.W < 50 {
				continue
			}
			fr := image.Rect(int(math.Floor(f.X)), int(math.Floor(f.Y)), int(math.Ceil(f.X+f.W)), int(math.Ceil(f.Y+f.H)))
			if !fr.Intersect(textOutputRect(s, *l)).Empty() {
				return Spec{}, fmt.Errorf("layer %d overlaps a detected face; move text manually", i)
			}
		}
	}
	z := CheckSafeZone(s, faces)
	if !z.OK {
		return Spec{}, fmt.Errorf("safe-zone repair could not fix: %s (text=%+v)", strings.Join(z.Problems, "; "), func() []image.Rectangle {
			var rs []image.Rectangle
			for _, l := range s.Layers {
				if l.Type == "text" {
					rs = append(rs, textOutputRect(s, l))
				}
			}
			return rs
		}())
	}
	return s, nil
}

// ResolveFaceBox transforms a canonical 1920x1080 source face through a frame
// layer's crop and placement. Callers can store the result in Geometry.FaceBoxes.
func ResolveFaceBox(layer Layer, face Face, source image.Image) (Box, bool) {
	f, ok := mapFaceToOutput(layer, face, source)
	if !ok {
		return Box{}, false
	}
	return Box{f.X, f.Y, f.W, f.H}, true
}
func frameKey(video string, t float64) string { return fmt.Sprintf("%s@%.6f", video, t) }

// mapFaceToOutput transforms source-frame face pixels through source crop,
// cover/contain focus, and output box geometry. The result is clipped to the box.
func mapFaceToOutput(l Layer, face Face, src image.Image) (Face, bool) {
	f, ok := mapFaceToOutputRaw(l, face, src)
	if !ok || len(l.Box) != 4 {
		return Face{}, false
	}
	box := rect(l.Box)
	x1 := maxFloat(f.X, float64(box.Min.X))
	y1 := maxFloat(f.Y, float64(box.Min.Y))
	x2 := minFloat(f.X+f.W, float64(box.Max.X))
	y2 := minFloat(f.Y+f.H, float64(box.Max.Y))
	if x2 <= x1 || y2 <= y1 {
		return Face{}, false
	}
	return Face{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}, true
}

// mapFaceToOutputRaw is mapFaceToOutput without clipping to the layer box, so a
// scaled head can extend outside the box and still pivot on the real chin.
func mapFaceToOutputRaw(l Layer, face Face, src image.Image) (Face, bool) {
	if src == nil || len(l.Box) != 4 || face.W <= 0 || face.H <= 0 {
		return Face{}, false
	}
	b := src.Bounds()
	sx, sy := float64(b.Dx())/1920, float64(b.Dy())/1080
	cx0, cy0, cx1, cy1 := 0.0, 0.0, float64(b.Dx()), float64(b.Dy())
	if len(l.Crop) == 4 {
		cx0, cy0, cx1, cy1 = l.Crop[0]*sx, l.Crop[1]*sy, l.Crop[2]*sx, l.Crop[3]*sy
	}
	fx, fy := focus(l.Focus)
	left, top, right, bottom := face.X*sx, face.Y*sy, (face.X+face.W)*sx, (face.Y+face.H)*sy
	left = maxFloat(left, cx0)
	top = maxFloat(top, cy0)
	right = minFloat(right, cx1)
	bottom = minFloat(bottom, cy1)
	if right <= left || bottom <= top {
		return Face{}, false
	}
	cw, ch := cx1-cx0, cy1-cy0
	box := rect(l.Box)
	scale := math.Max(float64(box.Dx())/cw, float64(box.Dy())/ch)
	if l.Fit == "contain" {
		scale = math.Min(float64(box.Dx())/cw, float64(box.Dy())/ch)
	}
	rw, rh := cw*scale, ch*scale
	ox, oy := float64(box.Min.X), float64(box.Min.Y)
	if l.Fit == "contain" {
		ox += (float64(box.Dx()) - rw) / 2
		oy += (float64(box.Dy()) - rh) / 2
	} else {
		ox -= math.Max(0, rw-float64(box.Dx())) * fx
		oy -= math.Max(0, rh-float64(box.Dy())) * fy
	}
	x1 := ox + (left-cx0)*scale
	x2 := ox + (right-cx0)*scale
	y1 := oy + (top-cy0)*scale
	y2 := oy + (bottom-cy0)*scale
	if x2 <= x1 || y2 <= y1 {
		return Face{}, false
	}
	return Face{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}, true
}
func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
func mergeSafe(a, b SafeZone) SafeZone {
	if !b.OK {
		a.OK = false
		a.Problems = append(a.Problems, b.Problems...)
	}
	return a
}
