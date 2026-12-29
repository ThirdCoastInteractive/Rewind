package poster

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
)

const (
	jawFeatherPx    = 12
	stickerStrokePx = 18
	stickerShadowDX = 10
	stickerShadowDY = 8
	stickerTiltDeg  = -4
)

// ErrNoStoredFaceObservation means the face index has no sample within 2.5 seconds.
// It does not mean a detector looked at the frame and found nobody.
var ErrNoStoredFaceObservation = errors.New("no stored face observation within 2.5 seconds")

func frameNeedsCutout(l Layer) bool {
	if l.Mask != "" || l.Pop == "sticker" || l.Pop == "float" {
		return true
	}
	return headScaleActive(l.HeadScale) || bodyScaleActive(l.BodyScale)
}

func frameNeedsFace(l Layer) bool {
	if l.Mask == "face" || l.Pop == "float" {
		return true
	}
	return headScaleActive(l.HeadScale) || bodyScaleActive(l.BodyScale)
}

func headScaleActive(v float64) bool { return v != 0 && v != 1 }

func bodyScaleActive(v float64) bool { return v != 0 && v != 1 }

func effectiveBobbleScales(l Layer) (head, body float64, onlyHead bool) {
	head = l.HeadScale
	if head == 0 {
		head = 1
	}
	body = l.BodyScale
	if body == 0 {
		body = 1
	}
	if l.Pop == "float" {
		onlyHead = true
		if !headScaleActive(l.HeadScale) {
			head = 2
		}
	}
	return head, body, onlyHead
}

// selectVisibleFace returns the face a cutout should use.
// A set FaceIndex must intersect the layer box. With no index, the largest
// face that intersects the box wins, so a bigger face cropped out of the panel
// does not hide the face the panel actually shows.
func selectVisibleFace(faces []Face, l Layer, src image.Image) (Face, error) {
	if l.FaceIndex != nil {
		chosen, err := selectLayerFace(faces, l.FaceIndex)
		if err != nil {
			return Face{}, err
		}
		if _, ok := mapFaceToOutput(l, chosen, src); !ok {
			return Face{}, errors.New("face is outside the frame")
		}
		return chosen, nil
	}
	best := -1
	bestArea := 0.0
	for i, f := range faces {
		if f.W <= 0 || f.H <= 0 {
			continue
		}
		mapped, ok := mapFaceToOutput(l, f, src)
		if !ok {
			continue
		}
		area := mapped.W * mapped.H
		if best < 0 || area > bestArea {
			best = i
			bestArea = area
		}
	}
	if best >= 0 {
		return faces[best], nil
	}
	if len(faces) == 0 {
		return Face{}, ErrNoStoredFaceObservation
	}
	return Face{}, errors.New("face is outside the frame")
}

func selectLayerFace(faces []Face, index *int) (Face, error) {
	if index != nil {
		i := *index
		if i < 0 || i >= len(faces) {
			return Face{}, fmt.Errorf("face_index %d out of range", i)
		}
		f := faces[i]
		if f.W <= 0 || f.H <= 0 {
			return Face{}, fmt.Errorf("face_index %d is empty", i)
		}
		return f, nil
	}
	best := -1
	bestArea := 0.0
	for i, f := range faces {
		if f.W <= 0 || f.H <= 0 {
			continue
		}
		area := f.W * f.H
		if best < 0 || area > bestArea {
			best = i
			bestArea = area
		}
	}
	if best < 0 {
		if len(faces) == 0 {
			return Face{}, ErrNoStoredFaceObservation
		}
		return Face{}, errors.New("no face found")
	}
	return faces[best], nil
}

func paintCutoutFrame(ctx context.Context, canvas *image.RGBA, fitted *image.RGBA, box image.Rectangle, l Layer, crop []float64, src image.Image, provider FrameProvider, videoID string, masks MaskReader) error {
	cut, err := frameCutout(ctx, canvas.Bounds(), fitted, box, l, crop, src, provider, videoID, masks)
	if err != nil {
		return err
	}
	draw.Draw(canvas, canvas.Bounds(), cut, cut.Bounds().Min, draw.Over)
	return nil
}

func frameCutout(ctx context.Context, canvas image.Rectangle, fitted *image.RGBA, box image.Rectangle, l Layer, crop []float64, src image.Image, provider FrameProvider, videoID string, masks MaskReader) (*image.RGBA, error) {
	var subject *image.RGBA
	if l.Mask == "subject" {
		// Render reads the stored PNG only. It does not call a segmenter.
		if strings.TrimSpace(l.MaskAssetID) == "" || masks == nil {
			return nil, errors.New("stored subject mask is unavailable")
		}
		raw, err := masks.Open(ctx, strings.TrimSpace(l.MaskAssetID))
		if err != nil {
			return nil, fmt.Errorf("stored subject mask: %w", err)
		}
		if raw == nil {
			return nil, errors.New("stored subject mask is unavailable")
		}
		fx, fy := focus(l.Focus)
		subject = fitImage(cropCorners(raw, crop), box.Dx(), box.Dy(), fx, fy, l.Fit)
	}
	var face *Face
	if frameNeedsFace(l) {
		fp, ok := provider.(FaceProvider)
		if !ok {
			return nil, errors.New("face detection unavailable")
		}
		faces, err := fp.Faces(ctx, videoID, l.T)
		if err != nil {
			return nil, fmt.Errorf("face detection: %w", err)
		}
		mappedLayer := l
		mappedLayer.Crop = crop
		chosen, err := selectVisibleFace(faces, mappedLayer, src)
		if err != nil {
			return nil, err
		}
		mapped, ok := mapFaceToOutputRaw(mappedLayer, chosen, src)
		if !ok {
			return nil, errors.New("face is outside the frame")
		}
		face = &mapped
	}
	return renderFrameCutout(canvas, fitted, box, face, subject, l), nil
}

// renderFrameCutout masks a fitted frame, scales the head and body about the
// chin, then applies sticker or float pop and rotation. The result is canvas-sized.
// face is in canvas pixels. subject is box-local and may be nil.
func renderFrameCutout(canvas image.Rectangle, fitted *image.RGBA, box image.Rectangle, face *Face, subject *image.RGBA, l Layer) *image.RGBA {
	src := cutoutSource(canvas, fitted, box, face, subject, l.Mask)
	head, body, onlyHead := effectiveBobbleScales(l)
	if face != nil && (head != 1 || body != 1 || onlyHead) {
		src = scaleAboutChin(src, *face, head, body, onlyHead)
	}
	if l.Pop == "sticker" || l.Pop == "float" {
		src = stickerize(src, l.Pop == "sticker")
	}
	if l.Pop == "sticker" {
		angle := l.Rotate
		if angle == 0 {
			angle = stickerTiltDeg
		}
		src = rotateCutout(src, box, angle)
	} else if l.Rotate != 0 {
		src = rotateCutout(src, box, l.Rotate)
	}
	return src
}

func cutoutSource(canvas image.Rectangle, fitted *image.RGBA, box image.Rectangle, face *Face, subject *image.RGBA, mask string) *image.RGBA {
	dst := image.NewRGBA(canvas)
	if fitted == nil || box.Empty() {
		return dst
	}
	fb := fitted.Bounds()
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			if !image.Pt(x, y).In(canvas) {
				continue
			}
			lx := fb.Min.X + x - box.Min.X
			ly := fb.Min.Y + y - box.Min.Y
			if !image.Pt(lx, ly).In(fb) {
				continue
			}
			i := fitted.PixOffset(lx, ly)
			r, g, b, a := fitted.Pix[i], fitted.Pix[i+1], fitted.Pix[i+2], fitted.Pix[i+3]
			cover := 255
			switch mask {
			case "face":
				if face == nil {
					cover = 0
				} else {
					cover = int(faceEllipseAlpha(float64(x), float64(y), *face))
				}
			case "subject":
				cover = 0
				if subject != nil {
					sb := subject.Bounds()
					sx := sb.Min.X + x - box.Min.X
					sy := sb.Min.Y + y - box.Min.Y
					if image.Pt(sx, sy).In(sb) {
						cover = int(subject.Pix[subject.PixOffset(sx, sy)+3])
					}
				}
			}
			if cover == 0 || a == 0 {
				continue
			}
			if cover != 255 || a != 255 {
				r = uint8(uint32(r) * uint32(cover) / 255)
				g = uint8(uint32(g) * uint32(cover) / 255)
				b = uint8(uint32(b) * uint32(cover) / 255)
				a = uint8(uint32(a) * uint32(cover) / 255)
			}
			di := dst.PixOffset(x, y)
			dst.Pix[di] = r
			dst.Pix[di+1] = g
			dst.Pix[di+2] = b
			dst.Pix[di+3] = a
		}
	}
	return dst
}

func faceEllipseAlpha(x, y float64, f Face) uint8 {
	rx := f.W / 2
	ry := f.H / 2
	if rx <= 0 || ry <= 0 {
		return 0
	}
	cx := f.X + f.W/2
	cy := f.Y + f.H/2
	dist := ellipseSignedDist(x, y, cx, cy, rx, ry)
	if dist <= 0 {
		return 255
	}
	// Soften only the jaw so the neck does not meet the cut on a hard line.
	if y < cy || dist >= jawFeatherPx {
		return 0
	}
	t := 1 - dist/jawFeatherPx
	return uint8(math.Round(255 * t))
}

func ellipseSignedDist(x, y, cx, cy, rx, ry float64) float64 {
	dx, dy := x-cx, y-cy
	ang := math.Atan2(dy, dx)
	c, s := math.Cos(ang), math.Sin(ang)
	denom := math.Hypot(ry*c, rx*s)
	if denom == 0 {
		return math.Inf(1)
	}
	return math.Hypot(dx, dy) - (rx * ry / denom)
}

func pointInHead(x, y float64, f Face) bool {
	rx := f.W / 2
	ry := f.H / 2
	if rx <= 0 || ry <= 0 {
		return false
	}
	cx := f.X + f.W/2
	cy := f.Y + f.H/2
	dist := ellipseSignedDist(x, y, cx, cy, rx, ry)
	if dist <= 0 {
		return true
	}
	return y >= cy && dist <= jawFeatherPx
}

func scaleAboutChin(src *image.RGBA, face Face, headScale, bodyScale float64, onlyHead bool) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	chinX := face.X + face.W/2
	chinY := face.Y + face.H
	if headScale == 0 {
		headScale = 1
	}
	if bodyScale == 0 {
		bodyScale = 1
	}
	b := src.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		fy := float64(y)
		for x := b.Min.X; x < b.Max.X; x++ {
			fx := float64(x)
			if !onlyHead {
				bsx := chinX + (fx-chinX)/bodyScale
				bsy := chinY + (fy-chinY)/bodyScale
				if !pointInHead(bsx, bsy, face) {
					if pr, pg, pb, pa, ok := nearestPix(src, bsx, bsy); ok && pa > 0 {
						di := dst.PixOffset(x, y)
						dst.Pix[di] = pr
						dst.Pix[di+1] = pg
						dst.Pix[di+2] = pb
						dst.Pix[di+3] = pa
					}
				}
			}
			hsx := chinX + (fx-chinX)/headScale
			hsy := chinY + (fy-chinY)/headScale
			if !pointInHead(hsx, hsy, face) {
				continue
			}
			pr, pg, pb, pa, ok := nearestPix(src, hsx, hsy)
			if !ok || pa == 0 {
				continue
			}
			overPremul(dst, x, y, pr, pg, pb, pa)
		}
	}
	return dst
}

func nearestPix(src *image.RGBA, x, y float64) (r, g, b, a uint8, ok bool) {
	ix := int(math.Round(x))
	iy := int(math.Round(y))
	if src == nil || !image.Pt(ix, iy).In(src.Bounds()) {
		return 0, 0, 0, 0, false
	}
	i := src.PixOffset(ix, iy)
	return src.Pix[i], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3], true
}

func overPremul(dst *image.RGBA, x, y int, sr, sg, sb, sa uint8) {
	if sa == 0 || !image.Pt(x, y).In(dst.Bounds()) {
		return
	}
	i := dst.PixOffset(x, y)
	if sa == 255 {
		dst.Pix[i] = sr
		dst.Pix[i+1] = sg
		dst.Pix[i+2] = sb
		dst.Pix[i+3] = 255
		return
	}
	inv := uint32(255 - sa)
	dst.Pix[i+0] = uint8(uint32(sr) + uint32(dst.Pix[i+0])*inv/255)
	dst.Pix[i+1] = uint8(uint32(sg) + uint32(dst.Pix[i+1])*inv/255)
	dst.Pix[i+2] = uint8(uint32(sb) + uint32(dst.Pix[i+2])*inv/255)
	dst.Pix[i+3] = uint8(uint32(sa) + uint32(dst.Pix[i+3])*inv/255)
}

func stickerize(src *image.RGBA, shadow bool) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	mask := alphaOf(src)
	grown := dilateMask(mask, stickerStrokePx)
	gb := grown.Bounds()
	if shadow {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				sx := x - b.Min.X - stickerShadowDX
				sy := y - b.Min.Y - stickerShadowDY
				if !image.Pt(gb.Min.X+sx, gb.Min.Y+sy).In(gb) {
					continue
				}
				ga := grown.AlphaAt(gb.Min.X+sx, gb.Min.Y+sy).A
				if ga == 0 {
					continue
				}
				di := dst.PixOffset(x, y)
				dst.Pix[di+3] = ga
			}
		}
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			ga := grown.AlphaAt(gb.Min.X+x-b.Min.X, gb.Min.Y+y-b.Min.Y).A
			if ga == 0 {
				continue
			}
			overPremul(dst, x, y, ga, ga, ga, ga)
		}
	}
	draw.Draw(dst, b, src, b.Min, draw.Over)
	return dst
}

func alphaOf(src *image.RGBA) *image.Alpha {
	if src == nil {
		return image.NewAlpha(image.Rect(0, 0, 1, 1))
	}
	b := src.Bounds()
	out := image.NewAlpha(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			out.SetAlpha(x, y, color.Alpha{A: src.RGBAAt(b.Min.X+x, b.Min.Y+y).A})
		}
	}
	return out
}

func rotateCutout(src *image.RGBA, box image.Rectangle, deg float64) *image.RGBA {
	if src == nil || deg == 0 {
		return src
	}
	pivotX := float64(box.Min.X) + float64(box.Dx())/2
	pivotY := float64(box.Min.Y) + float64(box.Dy())/2
	rad := deg * math.Pi / 180
	sin, cos := math.Sincos(rad)
	dst := image.NewRGBA(src.Bounds())
	b := src.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			dx := float64(x) - pivotX
			dy := float64(y) - pivotY
			sx := pivotX + dx*cos + dy*sin
			sy := pivotY - dx*sin + dy*cos
			r, g, bl, a := sampleBilinear(src, sx, sy)
			if a == 0 {
				continue
			}
			o := dst.PixOffset(x, y)
			dst.Pix[o] = r
			dst.Pix[o+1] = g
			dst.Pix[o+2] = bl
			dst.Pix[o+3] = a
		}
	}
	return dst
}
