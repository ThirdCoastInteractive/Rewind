package poster

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"strings"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

// HookStyle is the pixel-resolved text style for one hook box.
// SizePx, stroke, shadow, glow, and padding are pixels on the render canvas.
// The text file owns drawing. Template render calls DrawHook and must not reimplement it.
type HookStyle struct {
	Font           string
	SizePx         float64
	Fill           color.Color
	Fill2          color.Color
	EmphasisWord   string
	EmphasisIndex  *int
	EmphasisColor  color.Color
	EmphasisScale  float64
	StrokeColor    color.Color
	StrokePx       float64
	ShadowColor    color.Color
	ShadowPx       float64
	ShadowDX       float64
	ShadowDY       float64
	GlowColor      color.Color
	GlowPx         float64
	Highlight      color.Color
	HighlightPadPx float64
	MaxLines       int
	Align          string
}

type hookWord struct {
	text              string
	face              font.Face
	col               color.NRGBA
	adv, ascent, desc int
	emph              bool
}

type hookLine struct {
	words               []hookWord
	width, ascent, desc int
	space               int
}

type placedWord struct {
	hookWord
	x, baseline  int
	lineX, lineY int
	lineW, lineH int
}

// DrawHook paints text into a transparent image no larger than maxW by maxH.
// A font name that does not resolve is an error. There is no basicfont fallback.
func DrawHook(text string, style HookStyle, maxW, maxH int) (*image.RGBA, error) {
	if maxW < 1 {
		maxW = 1
	}
	if maxH < 1 {
		maxH = 1
	}
	parsed, err := openHookFont(style)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return image.NewRGBA(image.Rect(0, 0, maxW, maxH)), nil
	}
	start, floor := hookSizeLimits(style, maxH)
	size, err := fitHookSize(parsed, text, style, start, floor, maxW, maxH)
	if err != nil {
		return nil, err
	}
	placed, faces, err := layoutHook(parsed, text, style, size, maxW, maxH)
	defer releaseFaces(faces)
	if err != nil {
		return nil, err
	}
	return paintHook(style, placed, maxW, maxH), nil
}

func openHookFont(style HookStyle) (*opentype.Font, error) {
	name := strings.TrimSpace(style.Font)
	if name == "" {
		return nil, errors.New("font is required")
	}
	path := typefaces.File(name, true)
	if path == "" {
		return nil, fmt.Errorf("font %q is unavailable", name)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("font %q is unavailable", name)
	}
	parsed, err := opentype.Parse(b)
	if err != nil {
		return nil, fmt.Errorf("font %q is unavailable", name)
	}
	return parsed, nil
}

func hookSizeLimits(style HookStyle, maxH int) (start, floor float64) {
	start = style.SizePx
	if start <= 0 {
		start = thumbtmpl.HookDefaultSizeFrac * float64(maxH)
	}
	floor = 8
	if style.SizePx > 0 {
		minPx := style.SizePx * thumbtmpl.HookMinSizeFrac / thumbtmpl.HookDefaultSizeFrac
		if minPx > floor {
			floor = minPx
		}
	}
	if start < 1 {
		start = 1
	}
	return start, floor
}

func fitHookSize(parsed *opentype.Font, text string, style HookStyle, start, floor float64, maxW, maxH int) (float64, error) {
	try := func(size float64) (bool, error) {
		_, faces, fits, err := measureHook(parsed, text, style, size, maxW, maxH)
		releaseFaces(faces)
		return fits, err
	}
	if start <= floor {
		return start, nil
	}
	ok, err := try(start)
	if err != nil || ok {
		return start, err
	}
	lo, hi := floor, start
	best := floor
	for i := 0; i < 18; i++ {
		mid := (lo + hi) / 2
		ok, err = try(mid)
		if err != nil {
			return 0, err
		}
		if ok {
			best = mid
			lo = mid
		} else {
			hi = mid
		}
	}
	return best, nil
}

func measureHook(parsed *opentype.Font, text string, style HookStyle, size float64, maxW, maxH int) ([]hookLine, []font.Face, bool, error) {
	lines, faces, err := buildHookLines(parsed, text, style, size, maxW)
	if err != nil {
		return nil, faces, false, err
	}
	if len(lines) == 0 {
		return nil, faces, true, nil
	}
	left, right, top, bottom := hookPads(style)
	innerW := maxW - left - right
	if innerW < 1 {
		innerW = 1
	}
	gap := hookLineGap(size)
	contentH := 0
	fits := true
	for i, ln := range lines {
		if ln.width > innerW {
			fits = false
		}
		contentH += max(1, ln.ascent+ln.desc)
		if i > 0 {
			contentH += gap
		}
	}
	if contentH+top+bottom > maxH {
		fits = false
	}
	return lines, faces, fits, nil
}

func layoutHook(parsed *opentype.Font, text string, style HookStyle, size float64, maxW, maxH int) ([]placedWord, []font.Face, error) {
	lines, faces, err := buildHookLines(parsed, text, style, size, maxW)
	if err != nil || len(lines) == 0 {
		return nil, faces, err
	}
	left, right, top, bottom := hookPads(style)
	gap := hookLineGap(size)
	contentH := 0
	for i, ln := range lines {
		contentH += max(1, ln.ascent+ln.desc)
		if i > 0 {
			contentH += gap
		}
	}
	y := top
	if contentH+top+bottom <= maxH {
		y = (maxH-(contentH+top+bottom))/2 + top
	}
	align := hookAlign(style.Align)
	var placed []placedWord
	for _, ln := range lines {
		x := left
		switch align {
		case "left":
			x = left
		case "right":
			x = maxW - right - ln.width
		default:
			x = (maxW-(ln.width+left+right))/2 + left
		}
		baseline := y + ln.ascent
		cursor := x
		lineH := max(1, ln.ascent+ln.desc)
		for i, w := range ln.words {
			placed = append(placed, placedWord{
				hookWord: w,
				x:        cursor,
				baseline: baseline,
				lineX:    x,
				lineY:    y,
				lineW:    ln.width,
				lineH:    lineH,
			})
			cursor += w.adv
			if i+1 < len(ln.words) {
				cursor += ln.space
			}
		}
		y += lineH + gap
	}
	return placed, faces, nil
}

func buildHookLines(parsed *opentype.Font, text string, style HookStyle, size float64, maxW int) ([]hookLine, []font.Face, error) {
	tokens := strings.Fields(text)
	if len(tokens) == 0 {
		return nil, nil, nil
	}
	scale := style.EmphasisScale
	if scale <= 0 || math.Abs(scale-1) < 1e-3 {
		scale = 1
	}
	normal, err := newHookFace(parsed, size)
	if err != nil {
		return nil, nil, fmt.Errorf("font %q is unavailable", strings.TrimSpace(style.Font))
	}
	faces := []font.Face{normal}
	emphFace := normal
	if scale != 1 {
		emphFace, err = newHookFace(parsed, size*scale)
		if err != nil {
			releaseFaces(faces)
			return nil, nil, fmt.Errorf("font %q is unavailable", strings.TrimSpace(style.Font))
		}
		faces = append(faces, emphFace)
	}
	fill := hookNRGBA(style.Fill, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	emphCol := style.EmphasisColor
	if emphCol == nil {
		emphCol = style.Fill2
	}
	emphAt := emphasisAt(tokens, style)
	space := (&font.Drawer{Face: normal}).MeasureString(" ").Ceil()
	if space < 1 {
		space = max(1, int(math.Round(size*0.25)))
	}
	measured := make([]hookWord, len(tokens))
	for i, token := range tokens {
		face := normal
		col := fill
		emph := i == emphAt
		if emph {
			face = emphFace
			col = hookNRGBA(emphCol, fill)
		}
		adv, ascent, descent := measureHookWord(face, token, size)
		measured[i] = hookWord{text: token, face: face, col: col, adv: adv, ascent: ascent, desc: descent, emph: emph}
	}
	maxLines := style.MaxLines
	if maxLines <= 0 {
		maxLines = thumbtmpl.HookMaxLines
	}
	left, right, _, _ := hookPads(style)
	innerW := maxW - left - right
	if innerW < 1 {
		innerW = 1
	}
	lines := []hookLine{{space: space}}
	li := 0
	for _, w := range measured {
		if len(lines[li].words) > 0 && lines[li].width+space+w.adv > innerW && li+1 < maxLines {
			lines = append(lines, hookLine{space: space})
			li++
		}
		extra := w.adv
		if len(lines[li].words) > 0 {
			extra += space
		}
		lines[li].words = append(lines[li].words, w)
		lines[li].width += extra
		if w.ascent > lines[li].ascent {
			lines[li].ascent = w.ascent
		}
		if w.desc > lines[li].desc {
			lines[li].desc = w.desc
		}
	}
	return lines, faces, nil
}

func measureHookWord(face font.Face, word string, size float64) (adv, ascent, descent int) {
	adv = (&font.Drawer{Face: face}).MeasureString(word).Ceil()
	if adv < 1 {
		adv = max(1, int(math.Round(size*0.4)))
	}
	m := face.Metrics()
	ascent = m.Ascent.Ceil()
	descent = m.Descent.Ceil()
	if ascent < 1 {
		ascent = max(1, int(math.Round(size*0.8)))
	}
	return adv, ascent, descent
}

func paintHook(style HookStyle, placed []placedWord, maxW, maxH int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, maxW, maxH))
	if len(placed) == 0 {
		return dst
	}
	if style.Highlight != nil {
		pad := int(math.Ceil(math.Max(0, style.HighlightPadPx)))
		col := hookNRGBA(style.Highlight, color.NRGBA{R: 255, G: 220, A: 255})
		if !hasEmphasis(placed) {
			seen := map[[2]int]bool{}
			for _, p := range placed {
				key := [2]int{p.lineX, p.lineY}
				if seen[key] {
					continue
				}
				seen[key] = true
				r := image.Rect(p.lineX-pad, p.lineY-pad, p.lineX+p.lineW+pad, p.lineY+p.lineH+pad)
				draw.Draw(dst, r.Intersect(dst.Bounds()), image.NewUniform(col), image.Point{}, draw.Over)
			}
		} else {
			for _, p := range placed {
				if !p.emph {
					continue
				}
				r := image.Rect(p.x-pad, p.baseline-p.ascent-pad, p.x+p.adv+pad, p.baseline+p.desc+pad)
				draw.Draw(dst, r.Intersect(dst.Bounds()), image.NewUniform(col), image.Point{}, draw.Over)
			}
		}
	}
	glyphs := image.NewAlpha(dst.Bounds())
	masks := make([]*image.Alpha, len(placed))
	for i, p := range placed {
		masks[i] = rasterWords(p.face, []string{p.text}, []int{p.x}, maxW, maxH, p.baseline)
		maxAlpha(glyphs, masks[i])
	}
	stroke := ceilPx(style.StrokePx)
	shape := glyphs
	if stroke > 0 {
		shape = dilateMask(glyphs, stroke)
	}
	dx := int(math.Round(style.ShadowDX))
	dy := int(math.Round(style.ShadowDY))
	shadowR := ceilPx(style.ShadowPx)
	if dx != 0 || dy != 0 || shadowR > 0 {
		shadow := shape
		if shadowR > 0 {
			shadow = blurAlpha(shape, shadowR)
		}
		blit(dst, shadow, dx, dy, hookNRGBA(style.ShadowColor, color.NRGBA{A: 190}))
	}
	glowR := ceilPx(style.GlowPx)
	if glowR > 0 {
		halo := blurAlpha(shape, glowR)
		if glowR > 2 {
			halo = blurAlpha(halo, max(1, glowR/2))
		}
		blit(dst, halo, 0, 0, hookNRGBA(style.GlowColor, color.NRGBA{R: 255, G: 255, B: 255, A: 170}))
	}
	if stroke > 0 {
		blit(dst, shape, 0, 0, hookNRGBA(style.StrokeColor, color.NRGBA{A: 255}))
	}
	for i, p := range placed {
		blit(dst, masks[i], 0, 0, p.col)
	}
	return dst
}

func hasEmphasis(placed []placedWord) bool {
	for _, p := range placed {
		if p.emph {
			return true
		}
	}
	return false
}

func emphasisAt(words []string, style HookStyle) int {
	if style.EmphasisIndex != nil {
		i := *style.EmphasisIndex
		if i >= 0 && i < len(words) {
			return i
		}
	}
	want := strings.TrimSpace(style.EmphasisWord)
	if want == "" {
		return -1
	}
	for i, w := range words {
		if strings.EqualFold(w, want) {
			return i
		}
	}
	return -1
}

func hookAlign(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "left":
		return "left"
	case "right":
		return "right"
	default:
		return "center"
	}
}

func hookLineGap(size float64) int {
	gap := int(math.Round(size * 0.08))
	if gap < 0 {
		return 0
	}
	return gap
}

func hookPads(style HookStyle) (left, right, top, bottom int) {
	stroke := ceilPx(style.StrokePx)
	glow := ceilPx(style.GlowPx)
	glowPad := glow
	if glow > 2 {
		glowPad += max(1, glow/2)
	}
	shadowR := ceilPx(style.ShadowPx)
	dx := int(math.Round(style.ShadowDX))
	dy := int(math.Round(style.ShadowDY))
	hi := int(math.Ceil(math.Max(0, style.HighlightPadPx)))
	base := stroke + glowPad + shadowR + hi
	left = base + max(0, -dx)
	right = base + max(0, dx)
	top = base + max(0, -dy)
	bottom = base + max(0, dy)
	if base > 0 || dx != 0 || dy != 0 {
		left++
		right++
		top++
		bottom++
	}
	return left, right, top, bottom
}

func newHookFace(parsed *opentype.Font, size float64) (font.Face, error) {
	if math.IsNaN(size) || size < 1 {
		size = 1
	}
	if size > 2000 {
		size = 2000
	}
	return opentype.NewFace(parsed, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingNone,
	})
}

func releaseFaces(faces []font.Face) {
	seen := map[font.Face]bool{}
	for _, face := range faces {
		if face == nil || seen[face] {
			continue
		}
		seen[face] = true
		if c, ok := face.(interface{ Close() error }); ok {
			_ = c.Close()
		}
	}
}

func hookNRGBA(c color.Color, defaultColor color.NRGBA) color.NRGBA {
	if c == nil {
		return defaultColor
	}
	switch v := c.(type) {
	case color.NRGBA:
		return v
	case *color.NRGBA:
		if v == nil {
			return defaultColor
		}
		return *v
	}
	r, g, b, a := c.RGBA()
	if a == 0 {
		return color.NRGBA{}
	}
	return color.NRGBA{
		R: uint8((r * 255) / a),
		G: uint8((g * 255) / a),
		B: uint8((b * 255) / a),
		A: uint8(a >> 8),
	}
}

func ceilPx(v float64) int {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	n := int(math.Ceil(v))
	if n > 128 {
		return 128
	}
	return n
}

func maxAlpha(dst, src *image.Alpha) {
	if dst == nil || src == nil {
		return
	}
	b := dst.Bounds().Intersect(src.Bounds())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		di := dst.PixOffset(b.Min.X, y)
		si := src.PixOffset(b.Min.X, y)
		for x := 0; x < b.Dx(); x++ {
			if src.Pix[si+x] > dst.Pix[di+x] {
				dst.Pix[di+x] = src.Pix[si+x]
			}
		}
	}
}

func blurAlpha(src *image.Alpha, radius int) *image.Alpha {
	if src == nil || radius < 1 {
		return src
	}
	if radius > 64 {
		radius = 64
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	tight := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		copy(tight.Pix[y*tight.Stride:y*tight.Stride+w], src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):src.PixOffset(b.Min.X, b.Min.Y+y)+w])
	}
	return blurVert(blurHoriz(tight, radius), radius)
}

func blurHoriz(src *image.Alpha, radius int) *image.Alpha {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewAlpha(image.Rect(0, 0, w, h))
	prefix := make([]int, w+1)
	for y := 0; y < h; y++ {
		row := src.Pix[y*src.Stride : y*src.Stride+w]
		prefix[0] = 0
		for x := 0; x < w; x++ {
			prefix[x+1] = prefix[x] + int(row[x])
		}
		out := dst.Pix[y*dst.Stride : y*dst.Stride+w]
		for x := 0; x < w; x++ {
			x0 := max(0, x-radius)
			x1 := min(w-1, x+radius)
			out[x] = uint8((prefix[x1+1] - prefix[x0]) / (x1 - x0 + 1))
		}
	}
	return dst
}

func blurVert(src *image.Alpha, radius int) *image.Alpha {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewAlpha(image.Rect(0, 0, w, h))
	prefix := make([]int, h+1)
	for x := 0; x < w; x++ {
		prefix[0] = 0
		for y := 0; y < h; y++ {
			prefix[y+1] = prefix[y] + int(src.Pix[y*src.Stride+x])
		}
		for y := 0; y < h; y++ {
			y0 := max(0, y-radius)
			y1 := min(h-1, y+radius)
			dst.Pix[y*dst.Stride+x] = uint8((prefix[y1+1] - prefix[y0]) / (y1 - y0 + 1))
		}
	}
	return dst
}

// Legibility checks the mobile-size preview of img.
// hook is the hook's fraction rectangle on the full canvas.
// A low-contrast hook or a hook in the timestamp corner returns warnings.
func Legibility(img image.Image, aspect string, hook thumbtmpl.Rect) []thumbtmpl.Warning {
	var out []thumbtmpl.Warning
	if img == nil {
		return out
	}
	if thumbtmpl.Overlaps(hook, thumbtmpl.TimestampCorner(aspect)) {
		out = append(out, thumbtmpl.Warning{Code: thumbtmpl.WarnTimestamp, Detail: "hook intersects the timestamp corner"})
	}
	if hook.W <= 0 || hook.H <= 0 {
		return out
	}
	mw, mh := thumbtmpl.MobileSize(aspect)
	scaled := scaleImage(img, mw, mh)
	if hookContrast(scaled, hook) < thumbtmpl.MinLegibilityContrast {
		out = append(out, thumbtmpl.Warning{Code: thumbtmpl.WarnLowContrast, Detail: "hook contrast is below 3:1 at mobile size"})
	}
	return out
}

func scaleImage(src image.Image, w, h int) *image.RGBA {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if src == nil {
		return dst
	}
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	return dst
}

// hookContrast compares the dominant tones inside the hook on the mobile preview.
// A single tone is not a low-contrast alarm. Two tones below 3:1 are.
func hookContrast(img *image.RGBA, hook thumbtmpl.Rect) float64 {
	if img == nil {
		return 21
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 1 || h < 1 {
		return 21
	}
	x0 := b.Min.X + int(math.Floor(hook.X*float64(w)))
	y0 := b.Min.Y + int(math.Floor(hook.Y*float64(h)))
	x1 := b.Min.X + int(math.Ceil((hook.X+hook.W)*float64(w)))
	y1 := b.Min.Y + int(math.Ceil((hook.Y+hook.H)*float64(h)))
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	if x1 <= x0 || y1 <= y0 {
		return 21
	}
	const bins = 32
	var hist [bins]struct {
		n       int
		r, g, b int
	}
	total := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			lum := (54*int(c.R) + 183*int(c.G) + 19*int(c.B)) / 256
			bi := lum * bins / 256
			if bi < 0 {
				bi = 0
			}
			if bi >= bins {
				bi = bins - 1
			}
			hist[bi].n++
			hist[bi].r += int(c.R)
			hist[bi].g += int(c.G)
			hist[bi].b += int(c.B)
			total++
		}
	}
	if total == 0 {
		return 21
	}
	minCount := total / 80
	if minCount < 4 {
		minCount = 4
	}
	best := 0.0
	found := false
	for i := range hist {
		if hist[i].n < minCount {
			continue
		}
		for j := i + 1; j < len(hist); j++ {
			if hist[j].n < minCount {
				continue
			}
			ratio := binContrast(hist[i].n, hist[i].r, hist[i].g, hist[i].b, hist[j].n, hist[j].r, hist[j].g, hist[j].b)
			if !found || ratio > best {
				best = ratio
				found = true
			}
		}
	}
	if !found {
		return 21
	}
	return best
}

func binContrast(n1, r1, g1, b1, n2, r2, g2, b2 int) float64 {
	if n1 < 1 || n2 < 1 {
		return 21
	}
	c1 := thumbtmpl.RelLuminance(uint8(r1/n1), uint8(g1/n1), uint8(b1/n1))
	c2 := thumbtmpl.RelLuminance(uint8(r2/n2), uint8(g2/n2), uint8(b2/n2))
	return thumbtmpl.ContrastRatio(c1, c2)
}
