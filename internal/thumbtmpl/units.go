package thumbtmpl

import (
	"fmt"
	"math"
)

// AuthoredCanvas is the pixel size a legacy layer was designed at.
type AuthoredCanvas struct {
	W int
	H int
}

// Canvas returns the pixel size for an aspect. width is the horizontal side.
// Zero width uses the default: 1920 for 16:9 and 1080 otherwise.
func Canvas(aspect string, width int) (int, int, error) {
	if !knownAspect(aspect) {
		return 0, 0, fmt.Errorf("unknown aspect %q", aspect)
	}
	if width == 0 {
		width = DefaultWidth(aspect)
	}
	if width < 2 {
		return 0, 0, fmt.Errorf("width %d is too small", width)
	}
	aw, ah := aspectRatio(aspect)
	height := int(math.Round(float64(width) * float64(ah) / float64(aw)))
	if height < 2 {
		return 0, 0, fmt.Errorf("height for %s at width %d is too small", aspect, width)
	}
	return width, height, nil
}

// DefaultWidth is the horizontal pixel count used when the caller omits width.
func DefaultWidth(aspect string) int {
	switch aspect {
	case Aspect16x9:
		return 1920
	default:
		return 1080
	}
}

// YouTubeFloor is the smallest upload copy for an aspect, plus the byte cap.
// Landscape stays at 1280x720. Other aspects keep their default canvas.
func YouTubeFloor(aspect string) (w, h, maxBytes int, err error) {
	switch aspect {
	case Aspect16x9:
		return 1280, 720, MaxUploadBytes, nil
	case Aspect9x16:
		return 1080, 1920, MaxUploadBytes, nil
	case Aspect1x1:
		return 1080, 1080, MaxUploadBytes, nil
	case Aspect4x5:
		return 1080, 1350, MaxUploadBytes, nil
	default:
		return 0, 0, 0, fmt.Errorf("unknown aspect %q", aspect)
	}
}

// FractionBox converts a pixel box [x,y,w,h] using the canvas it was authored at.
func FractionBox(px [4]float64, c AuthoredCanvas) (x, y, w, h float64, err error) {
	if c.W < 2 || c.H < 2 {
		return 0, 0, 0, 0, fmt.Errorf("authored canvas %dx%d is too small", c.W, c.H)
	}
	return px[0] / float64(c.W), px[1] / float64(c.H), px[2] / float64(c.W), px[3] / float64(c.H), nil
}

// LengthFrac converts a pixel length authored against canvas height.
func LengthFrac(px float64, authoredH int) (float64, error) {
	if authoredH < 2 {
		return 0, fmt.Errorf("authored height %d is too small", authoredH)
	}
	return px / float64(authoredH), nil
}

// LengthPx converts a fraction of canvas height to pixels.
func LengthPx(frac float64, canvasH int) float64 {
	return frac * float64(canvasH)
}

// PixelBox converts a top-left fraction box to pixels on the render canvas.
func PixelBox(x, y, w, h float64, canvasW, canvasH int) (px, py, pw, ph float64) {
	return x * float64(canvasW), y * float64(canvasH), w * float64(canvasW), h * float64(canvasH)
}

// Rect is a top-left box in fraction or pixel space. The caller picks the space.
type Rect struct {
	X float64
	Y float64
	W float64
	H float64
}

// RectFromAnchor returns the top-left pixel rectangle for an anchored fraction box.
func RectFromAnchor(anchor string, x, y, w, h float64, canvasW, canvasH int) Rect {
	if anchor == "" {
		anchor = AnchorCenter
	}
	if anchor == AnchorFill {
		return Rect{X: 0, Y: 0, W: float64(canvasW), H: float64(canvasH)}
	}
	pw := w * float64(canvasW)
	ph := h * float64(canvasH)
	ax := x * float64(canvasW)
	ay := y * float64(canvasH)
	left, top := ax, ay
	switch anchor {
	case AnchorCenter:
		left, top = ax-pw/2, ay-ph/2
	case AnchorTop:
		left, top = ax-pw/2, ay
	case AnchorTopRight:
		left, top = ax-pw, ay
	case AnchorLeft:
		left, top = ax, ay-ph/2
	case AnchorRight:
		left, top = ax-pw, ay-ph/2
	case AnchorBottomLeft:
		left, top = ax, ay-ph
	case AnchorBottom:
		left, top = ax-pw/2, ay-ph
	case AnchorBottomRight:
		left, top = ax-pw, ay-ph
	case AnchorTopLeft:
	default:
		left, top = ax-pw/2, ay-ph/2
	}
	return Rect{X: left, Y: top, W: pw, H: ph}
}

// Upscaled reports that the destination is larger than the source on either axis.
func Upscaled(srcW, srcH, dstW, dstH int) bool {
	if srcW < 1 || srcH < 1 {
		return false
	}
	return dstW > srcW || dstH > srcH
}

func knownAspect(aspect string) bool {
	switch aspect {
	case Aspect16x9, Aspect9x16, Aspect1x1, Aspect4x5:
		return true
	default:
		return false
	}
}

func aspectRatio(aspect string) (w, h int) {
	switch aspect {
	case Aspect16x9:
		return 16, 9
	case Aspect9x16:
		return 9, 16
	case Aspect1x1:
		return 1, 1
	case Aspect4x5:
		return 4, 5
	default:
		return 16, 9
	}
}
