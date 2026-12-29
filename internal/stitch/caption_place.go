package stitch

import (
	"fmt"
	"math"
	"strings"
)

const (
	// CaptionPositionSeam is the midline of the frame, the boundary of an even two-pane stack.
	CaptionPositionSeam = "seam"
	// CaptionPositionTop keeps one line inside the upper safe area.
	CaptionPositionTop = "top"
	// CaptionPositionCenter is the middle of the canvas.
	CaptionPositionCenter = "center"
	// CaptionPositionLowerThird is the lower safe margin, above the bottom edge.
	CaptionPositionLowerThird = "lower_third"

	teaserMarginSide   = 0.08
	teaserMarginTop    = 0.08
	teaserMarginBottom = 0.10
)

// HeavyOutlineWidth is the bold caption stroke. 8px on a 1080-wide canvas, scaled with width.
func HeavyOutlineWidth(width int) float64 {
	return scaledPixels(width, 8)
}

func outlinedWidth(width int) float64 {
	return scaledPixels(width, 2)
}

func scaledPixels(width int, pxAt1080 float64) float64 {
	if width <= 0 {
		width = DefaultTeaserCanvasWidth
	}
	w := math.Round(pxAt1080 * float64(width) / float64(DefaultTeaserCanvasWidth))
	if w < 1 {
		return 1
	}
	return w
}

// CaptionUsesCenterAlignment reports that y is the seam or center anchor.
// Burn uses middle alignment for that point. A lower-third y does not match.
func CaptionUsesCenterAlignment(height int, y float64) bool {
	if height <= 0 || y <= 0 || math.IsNaN(y) || math.IsInf(y, 0) {
		return false
	}
	return math.Abs(y-float64(height)/2) <= 1
}

// PlaceCaptionAnchor returns the canvas point for seam, top, center, or lower_third.
// seam and center are (width/2, height/2). lower_third is the lower safe margin.
// top is the bottom of one line kept inside the upper safe area, because a
// non-center burn anchor is the bottom of the text.
func PlaceCaptionAnchor(width, height int, preset string, fontSize float64) (float64, float64, error) {
	if width <= 0 || height <= 0 {
		return 0, 0, fmt.Errorf("invalid canvas")
	}
	x := float64(width) / 2
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case CaptionPositionSeam, CaptionPositionCenter:
		return x, float64(height) / 2, nil
	case CaptionPositionTop:
		return x, captionTopY(width, height, fontSize), nil
	case CaptionPositionLowerThird:
		return x, float64(height) * (1 - teaserMarginBottom), nil
	default:
		return 0, 0, fmt.Errorf("unsupported caption position %q", preset)
	}
}

func captionTopY(width, height int, fontSize float64) float64 {
	if fontSize <= 0 {
		fontSize = 64 * math.Min(float64(width)/1080, float64(height)/1920)
		if fontSize < 24 {
			fontSize = 24
		}
	}
	y := float64(height)*teaserMarginTop + fontSize*1.2
	// Stay in the upper half so this anchor is not treated as the seam.
	if limit := float64(height) * 0.45; y > limit {
		y = limit
	}
	if y < 1 {
		y = 1
	}
	return y
}

func captionMarginsUnset(m TeaserCaptionMargins) bool {
	return m.Left == 0 && m.Right == 0 && m.Top == 0 && m.Bottom == 0
}

// portraitStackedTwoPane is a portrait canvas with a two_speakers layout.
// That mode stacks a top pane and a bottom pane. Side-by-side output is not used.
func portraitStackedTwoPane(d Document) bool {
	if d.Height <= d.Width || d.Width <= 0 || d.Height <= 0 {
		return false
	}
	for _, s := range d.Segments {
		if s.Layout != nil && s.Layout.Mode == TeaserLayoutTwoSpeakers {
			return true
		}
	}
	return false
}

func defaultCaptionSeam(d Document, opts TeaserCaptionOptions) bool {
	if !captionMarginsUnset(opts.Margins) {
		return false
	}
	return portraitStackedTwoPane(d)
}
