package thumbtmpl

import "math"

// MinLegibilityContrast is the WCAG ratio required on the mobile preview.
const MinLegibilityContrast = 3.0

// MobileSize is the preview used for the contrast check.
// Landscape is the 168x94 size from the spec.
func MobileSize(aspect string) (int, int) {
	switch aspect {
	case Aspect9x16:
		return 94, 168
	case Aspect1x1:
		return 120, 120
	case Aspect4x5:
		return 108, 135
	default:
		return 168, 94
	}
}

// TimestampCorner is the fraction rectangle YouTube's duration badge covers.
// Hook text that intersects it produces WarnTimestamp.
func TimestampCorner(aspect string) Rect {
	switch aspect {
	case Aspect9x16:
		return Rect{X: 0.62, Y: 0.90, W: 0.36, H: 0.08}
	case Aspect1x1, Aspect4x5:
		return Rect{X: 0.72, Y: 0.88, W: 0.26, H: 0.10}
	default:
		return Rect{X: 0.82, Y: 0.86, W: 0.16, H: 0.12}
	}
}

// Overlaps reports whether two fraction rectangles intersect.
func Overlaps(a, b Rect) bool {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return false
	}
	return a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
}

// RelLuminance is WCAG relative luminance for an 8-bit sRGB color.
func RelLuminance(r, g, b uint8) float64 {
	lin := func(v uint8) float64 {
		c := float64(v) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// ContrastRatio is the WCAG contrast ratio of two relative luminances.
func ContrastRatio(l1, l2 float64) float64 {
	hi, lo := l1, l2
	if lo > hi {
		hi, lo = lo, hi
	}
	return (hi + 0.05) / (lo + 0.05)
}
