package poster

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

// DrawWords paints words onto dst. A missing or unreadable font file returns
// an error containing "font" and leaves dst unchanged. Anton and Bebas are
// labels. With no font file, and no installed face for the label, the face
// is basicfont so a test does not need a TTF on disk.
func DrawWords(dst draw.Image, words []string, style Style) error {
	if dst == nil {
		return errNilImage
	}
	if style.Shadow != nil && style.Shadow.Blur != nil && *style.Shadow.Blur > 0 {
		return fmt.Errorf("thumbnail shadow blur is unsupported; set blur to 0")
	}
	if !hasWord(words) {
		return nil
	}
	face, err := openFace(style)
	if err != nil {
		return err
	}
	if c, ok := face.(interface{ Close() error }); ok {
		defer c.Close()
	}

	adv, space, ascent, descent, total := measure(face, words)
	stroke := 0
	if style.Outline != nil {
		stroke = pxClamp(style.Outline.Width, 0, 48)
	}
	if len(style.OutlineStack) > 0 {
		style.OutlineStack = append([]OutlineStroke(nil), style.OutlineStack...)
		stroke = 0
	}
	glow := 0
	if len(style.OutlineStack) > 0 {
		glow = 0
	}
	if style.Glow != nil && len(style.OutlineStack) == 0 {
		if style.Glow.Width == nil {
			glow = 4
		} else {
			glow = pxClamp(style.Glow.Width, 0, 48)
		}
	}
	dx, dy := 0, 0
	if style.Shadow != nil {
		dx = pxSigned(style.Shadow.DX, 6)
		dy = pxSigned(style.Shadow.DY, 6)
	}
	pad := drawWordsPadding(style)
	left, right, top, bottom := faceInkOverhang(face, words, ascent, descent)
	textH := ascent + descent
	if textH < 1 {
		textH = 13
	}
	layerW := total + pad*2 + left + right
	layerH := textH + pad*2 + top + bottom
	if layerW < 1 {
		layerW = 1
	}
	if layerH < 1 {
		layerH = 1
	}
	layer := image.NewRGBA(image.Rect(0, 0, layerW, layerH))
	xs := make([]int, len(words))
	x := pad + left
	for i := range words {
		xs[i] = x
		x += adv[i]
		if i+1 < len(words) {
			x += space
		}
	}
	baseline := pad + top + ascent

	paintHighlightBox(layer, style, words, xs, adv, baseline, ascent, descent)
	if style.Highlight != nil && style.Highlight.Word != nil {
		i := *style.Highlight.Word
		if i >= 0 && i < len(words) && adv[i] > 0 {
			col := colorOr(style.Highlight.Color, color.NRGBA{R: 255, G: 220, A: 255})
			padX, padY := 3, 3
			if len(style.Highlight.Pad) > 0 {
				padX = int(math.Max(0, style.Highlight.Pad[0]))
			}
			if len(style.Highlight.Pad) > 1 {
				padY = int(math.Max(0, style.Highlight.Pad[1]))
			}
			r := image.Rect(xs[i]-padX, baseline-ascent-padY, xs[i]+adv[i]+padX, baseline+descent+padY)
			draw.Draw(layer, r.Intersect(layer.Bounds()), image.NewUniform(col), image.Point{}, draw.Over)
		}
	}

	full := rasterWords(face, words, xs, layerW, layerH, baseline)
	if style.Shadow != nil {
		col := colorOr(style.Shadow.Color, color.NRGBA{A: 180})
		if style.Shadow.Opacity != nil {
			o := math.Max(0, math.Min(255, *style.Shadow.Opacity))
			col.A = uint8(o)
		}
		radius := stroke
		for _, o := range style.OutlineStack {
			radius += int(math.Round(o.Width))
		}
		shadow := full
		if radius > 0 {
			shadow = dilateMask(full, radius)
		}
		blit(layer, shadow, dx, dy, col)
	}
	if glow > 0 && len(style.OutlineStack) == 0 {
		col := colorOr(style.Glow.Color, color.NRGBA{R: 255, G: 255, B: 255, A: 140})
		for r := glow; r >= 1; r-- {
			fade := col
			fade.A = uint8(int(col.A) * (glow - r + 1) / (glow + 1))
			if fade.A == 0 {
				fade.A = 1
			}
			for _, dlt := range chebyshevRing(stroke + r) {
				blit(layer, full, dlt.X, dlt.Y, fade)
			}
		}
	}
	if len(style.OutlineStack) > 0 {
		total := 0
		for _, o := range style.OutlineStack {
			total += int(math.Round(o.Width))
		}
		radius := total
		for _, o := range style.OutlineStack {
			col := parseColor(o.Color, color.NRGBA{A: 255})
			drawDilated(layer, full, radius, col)
			radius -= int(math.Round(o.Width))
		}
	} else if stroke > 0 {
		col := colorOr(nil, color.NRGBA{A: 255})
		if style.Outline != nil {
			col = colorOr(style.Outline.Color, col)
		}
		for r := 1; r <= stroke; r++ {
			for _, dlt := range chebyshevRing(r) {
				blit(layer, full, dlt.X, dlt.Y, col)
			}
		}
	}
	topY := baseline - ascent
	botY := baseline + descent
	for i, word := range words {
		if strings.TrimSpace(word) == "" || adv[i] == 0 {
			continue
		}
		mask := rasterWords(face, []string{word}, []int{xs[i]}, layerW, layerH, baseline)
		top, bot, gradient := wordColor(style, i)
		if gradient {
			blitGradient(layer, mask, topY, botY, top, bot)
			continue
		}
		blit(layer, mask, 0, 0, top)
	}

	angle := 0.0
	if style.Rotation != nil {
		angle = *style.Rotation
	}
	painted := image.Image(layer)
	if math.Abs(math.Mod(angle, 360)) >= 0.01 {
		painted = rotateRGBA(layer, angle)
	}
	centerOver(dst, painted)
	return nil
}

// faceInkOverhang captures italic side bearings and glyphs whose ink extends
// above/below the nominal font metrics, in addition to the measured advances.
func faceInkOverhang(face font.Face, words []string, ascent, descent int) (left, right, top, bottom int) {
	_, space, _, _, total := measure(face, words)
	minX, maxX := 0, total
	minY, maxY := -ascent, descent
	pen := 0
	var previous rune
	for wi, word := range words {
		if wi > 0 {
			pen += space
			previous = 0
		}
		for _, r := range word {
			if previous != 0 {
				pen += face.Kern(previous, r).Ceil()
			}
			bounds, advance, ok := face.GlyphBounds(r)
			if ok {
				minX = min(minX, pen+bounds.Min.X.Floor())
				maxX = max(maxX, pen+bounds.Max.X.Ceil())
				minY = min(minY, bounds.Min.Y.Floor())
				maxY = max(maxY, bounds.Max.Y.Ceil())
			}
			pen += advance.Ceil()
			previous = r
		}
	}
	left, right = max(0, -minX), max(0, maxX-total)
	top, bottom = max(0, -ascent-minY), max(0, maxY-descent)
	return
}

func drawDilated(dst *image.RGBA, mask *image.Alpha, radius int, col color.NRGBA) {
	if radius < 0 {
		radius = 0
	}
	if radius > 96 {
		radius = 96
	}
	blit(dst, dilateMask(mask, radius), 0, 0, col)
}

// dilateMask applies a hard Chebyshev dilation in linear time per pixel.
func dilateMask(src *image.Alpha, radius int) *image.Alpha {
	if radius <= 0 {
		return src
	}
	if radius > 96 {
		radius = 96
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	tmp := image.NewAlpha(image.Rect(0, 0, w, h))
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	line := make([]uint8, max(w, h))
	result := make([]uint8, max(w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			line[x] = src.AlphaAt(b.Min.X+x, b.Min.Y+y).A
		}
		maxWindow(line[:w], result[:w], radius)
		copy(tmp.Pix[y*tmp.Stride:y*tmp.Stride+w], result[:w])
	}
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			line[y] = tmp.Pix[y*tmp.Stride+x]
		}
		maxWindow(line[:h], result[:h], radius)
		for y := 0; y < h; y++ {
			out.Pix[y*out.Stride+x] = result[y]
		}
	}
	return out
}

func maxWindow(src, dst []uint8, radius int) {
	deque := make([]int, len(src))
	head, tail := 0, 0
	right := -1
	for i := range src {
		end := min(len(src)-1, i+radius)
		for right < end {
			right++
			for tail > head && src[deque[tail-1]] <= src[right] {
				tail--
			}
			deque[tail] = right
			tail++
		}
		start := i - radius
		for tail > head && deque[head] < start {
			head++
		}
		if tail > head {
			dst[i] = src[deque[head]]
		}
	}
}

func hasWord(words []string) bool {
	for _, w := range words {
		if strings.TrimSpace(w) != "" {
			return true
		}
	}
	return false
}

func openFace(style Style) (font.Face, error) {
	path := resolveFontPath(style)
	if path == "" {
		name := strings.TrimSpace(style.FontFile)
		if name == "" {
			name = strings.TrimSpace(style.Name)
		}
		if name == "" {
			name = strings.TrimSpace(style.Font)
		}
		if name != "" {
			return nil, fmt.Errorf("font %q is unavailable", name)
		}
		return basicfont.Face7x13, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, errFontFile
	}
	f, err := opentype.Parse(b)
	if err != nil {
		return nil, errFontFile
	}
	size := 72.0
	if style.FontSize != nil && *style.FontSize > 0 {
		size = *style.FontSize
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingNone,
	})
	if err != nil {
		return nil, errFontFile
	}
	return face, nil
}

// resolveFontPath returns FontFile when it is set, even if the file is
// missing. A named font must resolve to an installed typeface.
func resolveFontPath(style Style) string {
	if p := strings.TrimSpace(style.FontFile); p != "" {
		return p
	}
	name := strings.TrimSpace(style.Name)
	if name == "" {
		name = strings.TrimSpace(style.Font)
	}
	if name == "" {
		return ""
	}
	switch strings.ToLower(name) {
	case "anton":
		name = "Anton"
	case "bebas", "bebas neue":
		name = "Bebas Neue"
	}
	p := typefaces.File(name, true)
	if p == "" {
		return ""
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	return p
}

func measure(face font.Face, words []string) (adv []int, space, ascent, descent, total int) {
	d := &font.Drawer{Face: face}
	space = d.MeasureString(" ").Ceil()
	if space < 1 {
		space = 4
	}
	m := face.Metrics()
	ascent = m.Ascent.Ceil()
	descent = m.Descent.Ceil()
	if ascent < 1 {
		ascent = 11
	}
	adv = make([]int, len(words))
	for i, word := range words {
		if i > 0 {
			total += space
		}
		adv[i] = d.MeasureString(word).Ceil()
		total += adv[i]
	}
	return adv, space, ascent, descent, total
}

func rasterWords(face font.Face, words []string, xs []int, w, h, baseline int) *image.Alpha {
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	d := &font.Drawer{Dst: rgba, Src: image.White, Face: face}
	for i, word := range words {
		if i >= len(xs) || strings.TrimSpace(word) == "" {
			continue
		}
		d.Dot = fixed.P(xs[i], baseline)
		d.DrawString(word)
	}
	a := image.NewAlpha(rgba.Bounds())
	for i := 0; i < len(a.Pix); i++ {
		a.Pix[i] = rgba.Pix[i*4+3]
	}
	return a
}

func wordColor(style Style, index int) (top, bot color.NRGBA, gradient bool) {
	top = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	bot = top
	if style.Fill != nil {
		if c := copyS(style.Fill.Top); c != nil {
			top = parseColor(*c, top)
		}
		if c := copyS(style.Fill.Bottom); c != nil {
			bot = parseColor(*c, top)
			gradient = bot != top
		}
	}
	if style.TwoTone != nil && style.TwoTone.Split != nil {
		split := *style.TwoTone.Split
		if split < 0 {
			split = 0
		}
		if index < split {
			if picked := copyS(style.TwoTone.First); picked != nil {
				top = parseColor(*picked, top)
				bot = top
				gradient = false
			}
		} else {
			top = parseColor(twoToneRest(style), top)
			bot = top
			gradient = false
		}
	}
	return top, bot, gradient
}

// twoToneRest is the color of words at and after the split. An explicit Rest
// wins, including white. Otherwise the word uses fill2, then accent, never an
// implied #ffffff.
func twoToneRest(style Style) string {
	if style.TwoTone != nil {
		if c := copyS(style.TwoTone.Rest); c != nil {
			return *c
		}
	}
	if c := copyS(style.Fill2); c != nil {
		return *c
	}
	if c := copyS(style.Accent); c != nil {
		return *c
	}
	return "#FFD400"
}

func paintHighlightBox(layer *image.RGBA, style Style, words []string, xs, adv []int, baseline, ascent, descent int) {
	if style.HighlightBox == nil || layer == nil {
		return
	}
	minX, maxX := 0, 0
	seen := false
	for i := range words {
		if i >= len(xs) || i >= len(adv) || strings.TrimSpace(words[i]) == "" || adv[i] <= 0 {
			continue
		}
		if !seen || xs[i] < minX {
			minX = xs[i]
		}
		end := xs[i] + adv[i]
		if !seen || end > maxX {
			maxX = end
		}
		seen = true
	}
	if !seen {
		return
	}
	padX, padY := 4, 3
	if len(style.HighlightBox.Pad) > 0 {
		padX = int(math.Round(math.Max(0, style.HighlightBox.Pad[0])))
	}
	if len(style.HighlightBox.Pad) > 1 {
		padY = int(math.Round(math.Max(0, style.HighlightBox.Pad[1])))
	}
	col := parseColor(style.HighlightBox.Color, color.NRGBA{R: 255, G: 220, A: 255})
	r := image.Rect(minX-padX, baseline-ascent-padY, maxX+padX, baseline+descent+padY)
	draw.Draw(layer, r.Intersect(layer.Bounds()), image.NewUniform(col), image.Point{}, draw.Over)
}

func blit(dst *image.RGBA, mask *image.Alpha, ox, oy int, c color.NRGBA) {
	if dst == nil || mask == nil {
		return
	}
	b := dst.Bounds()
	draw.DrawMask(dst, b, image.NewUniform(c), image.Point{}, mask, b.Min.Sub(image.Pt(ox, oy)), draw.Over)
}

func blitGradient(dst *image.RGBA, mask *image.Alpha, top, bot int, c1, c2 color.NRGBA) {
	if dst == nil || mask == nil {
		return
	}
	span := bot - top
	if span < 1 {
		span = 1
	}
	b := mask.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		t := float64(y-top) / float64(span)
		if t < 0 {
			t = 0
		}
		if t > 1 {
			t = 1
		}
		col := lerpNRGBA(c1, c2, t)
		row := mask.Pix[mask.PixOffset(b.Min.X, y) : mask.PixOffset(b.Min.X, y)+b.Dx()]
		for x := b.Min.X; x < b.Max.X; x++ {
			cov := row[x-b.Min.X]
			if cov == 0 {
				continue
			}
			pixel := col
			pixel.A = uint8(uint32(col.A) * uint32(cov) / 255)
			overNRGBA(dst, x, y, pixel)
		}
	}
}

func overNRGBA(dst *image.RGBA, x, y int, c color.NRGBA) {
	if !image.Pt(x, y).In(dst.Bounds()) {
		return
	}
	i := dst.PixOffset(x, y)
	sa := uint32(c.A)
	inv := 255 - sa
	dst.Pix[i+0] = uint8((uint32(c.R)*sa + uint32(dst.Pix[i+0])*inv) / 255)
	dst.Pix[i+1] = uint8((uint32(c.G)*sa + uint32(dst.Pix[i+1])*inv) / 255)
	dst.Pix[i+2] = uint8((uint32(c.B)*sa + uint32(dst.Pix[i+2])*inv) / 255)
	dst.Pix[i+3] = uint8((sa*255 + uint32(dst.Pix[i+3])*inv) / 255)
}

func lerpNRGBA(a, b color.NRGBA, t float64) color.NRGBA {
	u := 1 - t
	return color.NRGBA{
		R: uint8(float64(a.R)*u + float64(b.R)*t),
		G: uint8(float64(a.G)*u + float64(b.G)*t),
		B: uint8(float64(a.B)*u + float64(b.B)*t),
		A: uint8(float64(a.A)*u + float64(b.A)*t),
	}
}

func centerOver(dst draw.Image, src image.Image) {
	b := dst.Bounds()
	s := src.Bounds()
	x := b.Min.X + (b.Dx()-s.Dx())/2
	y := b.Min.Y + (b.Dy()-s.Dy())/2
	draw.Draw(dst, image.Rect(x, y, x+s.Dx(), y+s.Dy()), src, s.Min, draw.Over)
}

func chebyshevRing(r int) []image.Point {
	if r <= 0 {
		return nil
	}
	if r > 48 {
		r = 48
	}
	pts := make([]image.Point, 0, 8*r)
	for y := -r; y <= r; y++ {
		for x := -r; x <= r; x++ {
			if chebyshev(x, y) == r {
				pts = append(pts, image.Pt(x, y))
			}
		}
	}
	return pts
}

func chebyshev(x, y int) int {
	if x < 0 {
		x = -x
	}
	if y < 0 {
		y = -y
	}
	if y > x {
		return y
	}
	return x
}

func rotateRGBA(src *image.RGBA, deg float64) *image.RGBA {
	rad := deg * math.Pi / 180
	sin, cos := math.Sincos(rad)
	b := src.Bounds()
	w := float64(b.Dx())
	h := float64(b.Dy())
	cx := w / 2
	cy := h / 2
	rot := func(x, y float64) (float64, float64) {
		x -= cx
		y -= cy
		return cx + x*cos - y*sin, cy + x*sin + y*cos
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, p := range [...][2]float64{{0, 0}, {w, 0}, {0, h}, {w, h}} {
		x, y := rot(p[0], p[1])
		minX, minY = math.Min(minX, x), math.Min(minY, y)
		maxX, maxY = math.Max(maxX, x), math.Max(maxY, y)
	}
	dw := int(math.Ceil(maxX-minX)) + 1
	dh := int(math.Ceil(maxY-minY)) + 1
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for j := 0; j < dh; j++ {
		for i := 0; i < dw; i++ {
			wx := float64(i) + minX
			wy := float64(j) + minY
			x := wx - cx
			y := wy - cy
			sx := cx + x*cos + y*sin
			sy := cy - x*sin + y*cos
			r, g, bl, a := sampleBilinear(src, sx, sy)
			if a == 0 {
				continue
			}
			o := dst.PixOffset(i, j)
			dst.Pix[o] = r
			dst.Pix[o+1] = g
			dst.Pix[o+2] = bl
			dst.Pix[o+3] = a
		}
	}
	return dst
}

func sampleBilinear(src *image.RGBA, x, y float64) (r, g, b, a uint8) {
	bds := src.Bounds()
	x -= float64(bds.Min.X)
	y -= float64(bds.Min.Y)
	if x < -1 || y < -1 || x >= float64(bds.Dx()) || y >= float64(bds.Dy()) {
		return 0, 0, 0, 0
	}
	x0 := int(math.Floor(x))
	y0 := int(math.Floor(y))
	fx := x - float64(x0)
	fy := y - float64(y0)
	var sr, sg, sb, sa float64
	for dy := 0; dy <= 1; dy++ {
		wy := fy
		if dy == 0 {
			wy = 1 - fy
		}
		for dx := 0; dx <= 1; dx++ {
			wx := fx
			if dx == 0 {
				wx = 1 - fx
			}
			px := bds.Min.X + x0 + dx
			py := bds.Min.Y + y0 + dy
			if !image.Pt(px, py).In(bds) {
				continue
			}
			i := src.PixOffset(px, py)
			w := wx * wy
			sr += float64(src.Pix[i]) * w
			sg += float64(src.Pix[i+1]) * w
			sb += float64(src.Pix[i+2]) * w
			sa += float64(src.Pix[i+3]) * w
		}
	}
	return uint8(clamp255(sr)), uint8(clamp255(sg)), uint8(clamp255(sb)), uint8(clamp255(sa))
}

func clamp255(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func colorOr(p *string, whenMissing color.NRGBA) color.NRGBA {
	c := copyS(p)
	if c == nil {
		return whenMissing
	}
	return parseColor(*c, whenMissing)
}

func parseColor(s string, whenMissing color.NRGBA) color.NRGBA {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "#")
	var hex int
	switch len(s) {
	case 3:
		for _, c := range s {
			d := hexDigit(c)
			if d < 0 {
				return whenMissing
			}
			hex = hex<<8 | d<<4 | d
		}
		return color.NRGBA{R: uint8(hex >> 16), G: uint8(hex >> 8), B: uint8(hex), A: 255}
	case 6, 8:
		for _, c := range s {
			d := hexDigit(c)
			if d < 0 {
				return whenMissing
			}
			hex = hex<<4 | d
		}
		col := color.NRGBA{R: uint8(hex >> 16), G: uint8(hex >> 8), B: uint8(hex), A: 255}
		if len(s) == 8 {
			col = color.NRGBA{R: uint8(hex >> 24), G: uint8(hex >> 16), B: uint8(hex >> 8), A: uint8(hex)}
		}
		return col
	default:
		return whenMissing
	}
}

func hexDigit(c rune) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	default:
		return -1
	}
}

func pxClamp(p *float64, def, max int) int {
	n := def
	if p != nil {
		n = int(math.Round(*p))
	}
	if n < 0 {
		n = 0
	}
	if n > max {
		n = max
	}
	return n
}

func pxSigned(p *float64, def int) int {
	n := def
	if p != nil {
		n = int(math.Round(*p))
	}
	if n > 64 {
		return 64
	}
	if n < -64 {
		return -64
	}
	return n
}

func drawWordsPadding(style Style) int {
	stroke := 0
	if style.Outline != nil {
		stroke = pxClamp(style.Outline.Width, 0, 48)
	}
	stackPad := 0
	for _, outline := range style.OutlineStack {
		stackPad += int(math.Round(outline.Width))
	}
	glow := 0
	if style.Glow != nil && len(style.OutlineStack) == 0 {
		if style.Glow.Width == nil {
			glow = 4
		} else {
			glow = pxClamp(style.Glow.Width, 0, 48)
		}
	}
	dx, dy := 0, 0
	if style.Shadow != nil {
		dx, dy = pxSigned(style.Shadow.DX, 6), pxSigned(style.Shadow.DY, 6)
	}
	pad := max(stroke, stackPad) + glow + absInt(dx) + absInt(dy) + 6
	if style.Highlight != nil && len(style.Highlight.Pad) > 0 {
		pad = max(pad, int(math.Ceil(math.Max(0, style.Highlight.Pad[0]))))
	}
	if style.Highlight != nil && len(style.Highlight.Pad) > 1 {
		pad = max(pad, int(math.Ceil(math.Max(0, style.Highlight.Pad[1]))))
	}
	if style.HighlightBox != nil {
		if len(style.HighlightBox.Pad) == 0 {
			pad = max(pad, 4)
		}
		if len(style.HighlightBox.Pad) > 0 {
			pad = max(pad, int(math.Ceil(math.Max(0, style.HighlightBox.Pad[0]))))
		}
		if len(style.HighlightBox.Pad) > 1 {
			pad = max(pad, int(math.Ceil(math.Max(0, style.HighlightBox.Pad[1]))))
		}
	}
	return pad
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
