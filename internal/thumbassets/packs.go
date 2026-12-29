package thumbassets

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
)

const (
	kindSticker = "sticker"
	kindArrow   = "arrow"
	kindBurst   = "burst"
	kindTexture = "texture"
	canvas      = 128
	extPNG      = ".png"
	extJPG      = ".jpg"
	extJPEG     = ".jpeg"
)

type assetKey struct {
	kind string
	key  string
}

// Built-ins are stored under pack == kind. An empty pack selects that pack.
func catalog() []assetKey {
	return []assetKey{
		{kindTexture, "paper"},
		{kindTexture, "red_tabloid"},
		{kindTexture, "newsroom"},
		{kindTexture, "casino"},
		{kindSticker, "star"},
		{kindSticker, "bolt"},
		{kindArrow, "right"},
		{kindArrow, "down"},
		{kindBurst, "boom"},
		{kindBurst, "pow"},
	}
}

func render(kind, key string) (*image.NRGBA, error) {
	switch kind + "/" + key {
	case kindTexture + "/paper":
		return drawPaper(), nil
	case kindTexture + "/red_tabloid":
		return drawRedTabloid(), nil
	case kindTexture + "/newsroom":
		return drawNewsroom(), nil
	case kindTexture + "/casino":
		return drawCasino(), nil
	case kindSticker + "/star":
		return drawStar(), nil
	case kindSticker + "/bolt":
		return drawBolt(), nil
	case kindArrow + "/right":
		return drawArrowRight(), nil
	case kindArrow + "/down":
		return drawArrowDown(), nil
	case kindBurst + "/boom":
		return drawBoom(), nil
	case kindBurst + "/pow":
		return drawPow(), nil
	default:
		return nil, os.ErrNotExist
	}
}

// writeBuiltins regenerates the checked-in PNGs under dir (packs/ when run from this package).
func writeBuiltins(dir string) error {
	for _, item := range catalog() {
		img, err := render(item.kind, item.key)
		if err != nil {
			return err
		}
		sub := filepath.Join(dir, item.kind)
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return err
		}
		if err := writePNG(filepath.Join(sub, item.key+extPNG), img); err != nil {
			return err
		}
	}
	return nil
}

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	encodeErr := png.Encode(f, img)
	closeErr := f.Close()
	if encodeErr != nil {
		return encodeErr
	}
	return closeErr
}

func newCanvas() *image.NRGBA {
	return image.NewNRGBA(image.Rect(0, 0, canvas, canvas))
}

func fillRect(dst *image.NRGBA, r image.Rectangle, c color.NRGBA) {
	draw.Draw(dst, r.Intersect(dst.Bounds()), image.NewUniform(c), image.Point{}, draw.Src)
}

func drawNoisy(img *image.NRGBA, r image.Rectangle, base color.NRGBA, amp, seed int) {
	r = r.Intersect(img.Bounds())
	span := amp*2 + 1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			j := hash(x/4, y/4, seed)%span - amp
			img.SetNRGBA(x, y, color.NRGBA{
				R: clamp8(int(base.R) + j),
				G: clamp8(int(base.G) + j),
				B: clamp8(int(base.B) + j),
				A: 255,
			})
		}
	}
}

func drawPaper() *image.NRGBA {
	img := newCanvas()
	fillRect(img, img.Bounds(), color.NRGBA{R: 226, G: 214, B: 186, A: 255})
	drawNoisy(img, img.Bounds(), color.NRGBA{R: 226, G: 214, B: 186, A: 255}, 12, 1)
	for y := 6; y < canvas; y += 11 {
		for x := 0; x < canvas; x++ {
			p := img.NRGBAAt(x, y)
			p.R = clamp8(int(p.R) - 22)
			p.G = clamp8(int(p.G) - 16)
			p.B = clamp8(int(p.B) - 10)
			img.SetNRGBA(x, y, p)
		}
	}
	return img
}

func drawRedTabloid() *image.NRGBA {
	img := newCanvas()
	red := color.NRGBA{R: 198, G: 30, B: 34, A: 255}
	fillRect(img, img.Bounds(), red)
	drawNoisy(img, img.Bounds(), red, 10, 4)
	band := image.Rect(0, 46, canvas, 82)
	dark := color.NRGBA{R: 92, G: 10, B: 16, A: 255}
	fillRect(img, band, dark)
	drawNoisy(img, band, dark, 8, 5)
	return img
}

func drawNewsroom() *image.NRGBA {
	img := newCanvas()
	blue := color.NRGBA{R: 12, G: 34, B: 78, A: 255}
	fillRect(img, img.Bounds(), blue)
	drawNoisy(img, img.Bounds(), blue, 8, 6)
	bar := image.Rect(0, 98, canvas, 106)
	light := color.NRGBA{R: 234, G: 240, B: 248, A: 255}
	fillRect(img, bar, light)
	drawNoisy(img, bar, light, 4, 7)
	return img
}

func drawCasino() *image.NRGBA {
	img := newCanvas()
	felt := color.NRGBA{R: 16, G: 108, B: 52, A: 255}
	fillRect(img, img.Bounds(), felt)
	drawNoisy(img, img.Bounds(), felt, 16, 8)
	speck := color.NRGBA{R: 6, G: 58, B: 28, A: 255}
	for i := 0; i < 48; i++ {
		x := hash(i, 3, 9) % (canvas - 3)
		y := hash(i, 9, 2) % (canvas - 3)
		fillRect(img, image.Rect(x, y, x+3, y+2), speck)
	}
	return img
}

func drawStar() *image.NRGBA {
	img := newCanvas()
	edge := color.NRGBA{R: 120, G: 68, B: 8, A: 255}
	fill := color.NRGBA{R: 255, G: 196, B: 32, A: 255}
	fillPolygon(img, regularStar(64, 64, 58, 26, 5, -math.Pi/2), edge)
	fillPolygon(img, regularStar(64, 64, 48, 20, 5, -math.Pi/2), fill)
	return img
}

func drawBolt() *image.NRGBA {
	img := newCanvas()
	yellow := color.NRGBA{R: 255, G: 210, B: 24, A: 255}
	strokePolyline(img, []image.Point{{92, 12}, {50, 66}, {76, 60}, {40, 116}}, 12, yellow)
	return img
}

func drawArrowRight() *image.NRGBA {
	img := newCanvas()
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	fillRect(img, image.Rect(16, 50, 74, 78), white)
	fillPolygon(img, []image.Point{{68, 30}, {114, 64}, {68, 98}}, white)
	return img
}

func drawArrowDown() *image.NRGBA {
	img := newCanvas()
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	fillRect(img, image.Rect(50, 16, 78, 74), white)
	fillPolygon(img, []image.Point{{30, 68}, {64, 114}, {98, 68}}, white)
	return img
}

func drawBoom() *image.NRGBA {
	img := newCanvas()
	edge := color.NRGBA{R: 120, G: 42, B: 8, A: 255}
	fill := color.NRGBA{R: 255, G: 128, B: 24, A: 255}
	fillPolygon(img, jagged(64, 64, 14, -math.Pi/2, 60, 30, 11), edge)
	fillPolygon(img, jagged(64, 64, 14, -math.Pi/2, 50, 24, 11), fill)
	return img
}

func drawPow() *image.NRGBA {
	img := newCanvas()
	edge := color.NRGBA{R: 110, G: 8, B: 32, A: 255}
	fill := color.NRGBA{R: 230, G: 36, B: 72, A: 255}
	fillPolygon(img, jagged(64, 64, 8, math.Pi/10, 58, 38, 13), edge)
	fillPolygon(img, jagged(64, 64, 8, math.Pi/10, 46, 30, 13), fill)
	return img
}

func regularStar(cx, cy, outer, inner float64, n int, rot float64) []image.Point {
	pts := make([]image.Point, 0, n*2)
	for i := 0; i < n*2; i++ {
		r := outer
		if i%2 == 1 {
			r = inner
		}
		ang := rot + float64(i)*math.Pi/float64(n)
		pts = append(pts, image.Point{
			X: int(math.Round(cx + r*math.Cos(ang))),
			Y: int(math.Round(cy + r*math.Sin(ang))),
		})
	}
	return pts
}

func jagged(cx, cy float64, spikes int, rot, outer, inner float64, seed int) []image.Point {
	pts := make([]image.Point, 0, spikes*2)
	for i := 0; i < spikes*2; i++ {
		r := inner
		if i%2 == 0 {
			r = outer + float64(hash(i, seed, 3)%13-6)
		}
		ang := rot + float64(i)*math.Pi/float64(spikes)
		pts = append(pts, image.Point{
			X: int(math.Round(cx + r*math.Cos(ang))),
			Y: int(math.Round(cy + r*math.Sin(ang))),
		})
	}
	return pts
}

func fillPolygon(dst *image.NRGBA, pts []image.Point, c color.NRGBA) {
	if len(pts) < 3 {
		return
	}
	minY, maxY := polygonYRange(pts, dst.Bounds())
	for y := minY; y <= maxY; y++ {
		paintPairs(dst, y, scanline(pts, y), c)
	}
}

func polygonYRange(pts []image.Point, b image.Rectangle) (int, int) {
	minY, maxY := pts[0].Y, pts[0].Y
	for _, p := range pts[1:] {
		if p.Y < minY {
			minY = p.Y
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}
	if minY < b.Min.Y {
		minY = b.Min.Y
	}
	if maxY >= b.Max.Y {
		maxY = b.Max.Y - 1
	}
	return minY, maxY
}

func scanline(pts []image.Point, y int) []float64 {
	xs := make([]float64, 0, len(pts))
	for i := 0; i < len(pts); i++ {
		a := pts[i]
		b := pts[(i+1)%len(pts)]
		if !edgeHits(y, a.Y, b.Y) {
			continue
		}
		t := float64(y-a.Y) / float64(b.Y-a.Y)
		xs = append(xs, float64(a.X)+t*float64(b.X-a.X))
	}
	sort.Float64s(xs)
	return xs
}

func edgeHits(y, y0, y1 int) bool {
	if y0 == y1 {
		return false
	}
	return (y0 <= y && y < y1) || (y1 <= y && y < y0)
}

func paintPairs(dst *image.NRGBA, y int, xs []float64, c color.NRGBA) {
	b := dst.Bounds()
	for i := 0; i+1 < len(xs); i += 2 {
		x0 := int(math.Ceil(xs[i]))
		x1 := int(math.Floor(xs[i+1]))
		if x0 < b.Min.X {
			x0 = b.Min.X
		}
		if x1 >= b.Max.X {
			x1 = b.Max.X - 1
		}
		for x := x0; x <= x1; x++ {
			dst.SetNRGBA(x, y, c)
		}
	}
}

func strokePolyline(dst *image.NRGBA, pts []image.Point, radius int, c color.NRGBA) {
	if len(pts) == 0 {
		return
	}
	fillDisk(dst, pts[0].X, pts[0].Y, radius, c)
	for i := 1; i < len(pts); i++ {
		strokeSegment(dst, pts[i-1], pts[i], radius, c)
	}
}

func strokeSegment(dst *image.NRGBA, a, b image.Point, radius int, c color.NRGBA) {
	dx := b.X - a.X
	dy := b.Y - a.Y
	steps := iabs(dx)
	if iabs(dy) > steps {
		steps = iabs(dy)
	}
	if steps == 0 {
		fillDisk(dst, a.X, a.Y, radius, c)
		return
	}
	for i := 0; i <= steps; i++ {
		x := a.X + dx*i/steps
		y := a.Y + dy*i/steps
		fillDisk(dst, x, y, radius, c)
	}
}

func fillDisk(dst *image.NRGBA, cx, cy, r int, c color.NRGBA) {
	r2 := r * r
	b := dst.Bounds()
	for y := cy - r; y <= cy+r; y++ {
		for x := cx - r; x <= cx+r; x++ {
			if (x-cx)*(x-cx)+(y-cy)*(y-cy) > r2 {
				continue
			}
			if image.Pt(x, y).In(b) {
				dst.SetNRGBA(x, y, c)
			}
		}
	}
}

func hash(x, y, seed int) int {
	n := x*374761393 + y*668265263 + seed*1442695041
	n = (n ^ (n >> 13)) * 1274126177
	return (n ^ (n >> 16)) & 0xff
}

func clamp8(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func iabs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
