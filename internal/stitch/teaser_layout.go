package stitch

import "fmt"
import (
	"math"
	"strconv"
	"strings"
)

const (
	// DefaultTeaserCanvasWidth is the default portrait teaser width in pixels.
	DefaultTeaserCanvasWidth = 1080
	// DefaultTeaserCanvasHeight is the default portrait teaser height in pixels.
	DefaultTeaserCanvasHeight = 1920

	// TeaserLayoutSingleSpeaker crops one source region to fill the canvas.
	TeaserLayoutSingleSpeaker = "single_speaker"
	// TeaserLayoutTwoSpeakers stacks two source regions vertically.
	TeaserLayoutTwoSpeakers = "two_speakers"
	// TeaserLayoutScreenHosts puts the watched screen above two hosts.
	// Crops are ordered screen, host A, host B.
	TeaserLayoutScreenHosts = "screen_hosts"
	// TeaserLayoutPictureInPicture fills the canvas with crop 0 and overlays crop 1 at the bottom-right.
	TeaserLayoutPictureInPicture = "picture_in_picture"
	// TeaserLayoutPreserveScene keeps the source scene visible over a blurred background.
	TeaserLayoutPreserveScene = "preserve_scene"
)

// TeaserCrop is a normalized top-left crop rectangle in source coordinates.
// Name is optional. Duplicate non-empty names in one layout are rejected.
type TeaserCrop struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Name   string  `json:"name,omitempty"`
}

// TeaserKeyframe changes split and crops at At, in seconds from this segment's in-point.
// Mode and fit stay on the layout. At 0 replaces the opening arrangement.
type TeaserKeyframe struct {
	At    float64      `json:"at"`
	Split string       `json:"split,omitempty"`
	Crops []TeaserCrop `json:"crops"`
}

// TeaserLayout describes how a segment is composed on a portrait teaser canvas.
// Split is "", "50/50", or "60/40". Fit is "", "cover", or "contain".
// Keyframes are hard cuts. Multicam shots still win over this layout at encode time.
type TeaserLayout struct {
	Mode      string           `json:"mode"`
	Split     string           `json:"split,omitempty"`
	Fit       string           `json:"fit,omitempty"`
	Crops     []TeaserCrop     `json:"crops"`
	Keyframes []TeaserKeyframe `json:"keyframes,omitempty"`
}

// NormalizeTeaserSplit accepts an A/B percentage or the shorthand A and
// returns a canonical A/B string. The named cam_top_pip preset is resolved by
// the renderer once the source dimensions are known.
func NormalizeTeaserSplit(split string) (string, error) {
	split = strings.TrimSpace(split)
	if split == "" || split == "cam_top_pip" {
		return split, nil
	}
	parts := strings.Split(split, "/")
	if len(parts) > 2 || len(parts) == 0 {
		return "", invalidTeaserSplit(split)
	}
	a, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	if err != nil || math.IsNaN(a) || math.IsInf(a, 0) {
		return "", invalidTeaserSplit(split)
	}
	b := 100 - a
	if len(parts) == 2 {
		b, err = strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err != nil || math.IsNaN(b) || math.IsInf(b, 0) || math.Abs(a+b-100) > 0.00001 {
			return "", invalidTeaserSplit(split)
		}
	}
	if a < 20 || a > 80 {
		return "", fmt.Errorf("teaser split %q is outside the allowed 20/80 to 80/20 range", split)
	}
	return fmt.Sprintf("%s/%s", formatSplitPercent(a), formatSplitPercent(b)), nil
}

func formatSplitPercent(v float64) string {
	if v == math.Trunc(v) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func invalidTeaserSplit(split string) error {
	return fmt.Errorf("invalid teaser split %q; use A/B with A+B=100 and A from 20 to 80, or shorthand A", split)
}

// CamTopPIPSplit returns the exact vertical pane split that fits the supplied
// source crop to the output width without scaling it beyond its aspect ratio.
// The result is not limited to the 20/80 shorthand range. A tall facecam can
// need more than 80 percent of a 9:16 frame.
func CamTopPIPSplit(crop TeaserCrop, sourceWidth, sourceHeight, canvasWidth, canvasHeight int) (string, error) {
	if sourceWidth <= 0 || sourceHeight <= 0 || canvasWidth <= 0 || canvasHeight <= 0 || crop.Width <= 0 || crop.Height <= 0 {
		return "", fmt.Errorf("cam_top_pip requires valid source, canvas, and crop dimensions")
	}
	aspect := (crop.Width * float64(sourceWidth)) / (crop.Height * float64(sourceHeight))
	if aspect <= 0 || math.IsNaN(aspect) || math.IsInf(aspect, 0) {
		return "", fmt.Errorf("cam_top_pip crop has invalid aspect ratio")
	}
	topPercent := float64(canvasWidth) / aspect * 100 / float64(canvasHeight)
	if topPercent <= 0 || topPercent >= 100 {
		return "", fmt.Errorf("cam_top_pip top pane would be %.1f%%; both panes need a positive share of the canvas", topPercent)
	}
	return fmt.Sprintf("%s/%s", formatSplitPercent(topPercent), formatSplitPercent(100-topPercent)), nil
}

// CropUpscaleFactor returns the estimated source-to-pane scale and source crop
// dimensions for the fit mode used by the Stitch renderer.
func CropUpscaleFactor(crop TeaserCrop, sourceWidth, sourceHeight, paneWidth, paneHeight int, fit string) (float64, int, int, error) {
	if sourceWidth <= 0 || sourceHeight <= 0 || paneWidth <= 0 || paneHeight <= 0 || crop.Width <= 0 || crop.Height <= 0 {
		return 0, 0, 0, fmt.Errorf("source, pane, and crop dimensions must be positive")
	}
	cropWidth := int(math.Round(crop.Width * float64(sourceWidth)))
	cropHeight := int(math.Round(crop.Height * float64(sourceHeight)))
	if cropWidth <= 0 || cropHeight <= 0 {
		return 0, 0, 0, fmt.Errorf("source crop dimensions must be positive")
	}
	sx := float64(paneWidth) / float64(cropWidth)
	sy := float64(paneHeight) / float64(cropHeight)
	if fit == "contain" {
		return math.Min(sx, sy), cropWidth, cropHeight, nil
	}
	return math.Max(sx, sy), cropWidth, cropHeight, nil
}

// TwoPaneSplitCrops returns full-width source panes for a vertical stack.
// The first percentage controls the top pane. Validation does not require these crops.
func TwoPaneSplitCrops(split string) ([]TeaserCrop, error) {
	normalized, err := NormalizeTeaserSplit(split)
	if err != nil {
		return nil, err
	}
	if normalized == "cam_top_pip" {
		return nil, fmt.Errorf("cam_top_pip must be resolved from its source crop before creating pane crops")
	}
	first := 50.0
	if normalized != "" {
		first, _ = strconv.ParseFloat(strings.Split(normalized, "/")[0], 64)
	}
	cut := first / 100
	return []TeaserCrop{{X: 0, Y: 0, Width: 1, Height: cut}, {X: 0, Y: cut, Width: 1, Height: 1 - cut}}, nil
}

// Validate checks a teaser layout's mode and normalized crop rectangles.
func (l *TeaserLayout) Validate() error {
	if l == nil {
		return fmt.Errorf("layout is required")
	}
	var err error
	if l.Split, err = NormalizeTeaserSplit(l.Split); err != nil {
		return err
	}
	switch l.Fit {
	case "", "cover", "contain":
	default:
		return fmt.Errorf("unknown teaser fit %q", l.Fit)
	}
	if err := validateTeaserCrops(l.Mode, l.Crops); err != nil {
		return err
	}
	prev := -1.0
	for i, key := range l.Keyframes {
		if !finite(key.At) || key.At < 0 {
			return fmt.Errorf("teaser keyframe %d has an invalid time", i)
		}
		if key.At <= prev {
			return fmt.Errorf("teaser keyframe %d time must increase", i)
		}
		prev = key.At
		if l.Keyframes[i].Split, err = NormalizeTeaserSplit(key.Split); err != nil {
			return fmt.Errorf("teaser keyframe %d: %w", i, err)
		}
		if err := validateTeaserCrops(l.Mode, key.Crops); err != nil {
			return fmt.Errorf("teaser keyframe %d: %w", i, err)
		}
	}
	return nil
}

func validateTeaserCrops(mode string, crops []TeaserCrop) error {
	switch mode {
	case TeaserLayoutSingleSpeaker:
		if len(crops) != 1 {
			return fmt.Errorf("single_speaker layout requires one crop")
		}
	case TeaserLayoutTwoSpeakers:
		if len(crops) != 2 {
			return fmt.Errorf("two_speakers layout requires two crops")
		}
	case TeaserLayoutScreenHosts:
		if len(crops) != 3 {
			return fmt.Errorf("screen_hosts layout requires three crops")
		}
	case TeaserLayoutPictureInPicture:
		if len(crops) != 2 {
			return fmt.Errorf("picture_in_picture layout requires two crops")
		}
	case TeaserLayoutPreserveScene:
		if len(crops) > 1 {
			return fmt.Errorf("preserve_scene layout accepts at most one crop")
		}
	default:
		return fmt.Errorf("unknown teaser layout mode %q", mode)
	}
	seen := map[string]bool{}
	for i, c := range crops {
		if !finite(c.X) || !finite(c.Y) || !finite(c.Width) || !finite(c.Height) || c.X < 0 || c.Y < 0 || c.Width <= 0 || c.Height <= 0 || c.X+c.Width > 1 || c.Y+c.Height > 1 {
			return fmt.Errorf("invalid teaser crop %d", i)
		}
		if c.Name == "" {
			continue
		}
		if seen[c.Name] {
			return fmt.Errorf("duplicate teaser crop name %q", c.Name)
		}
		seen[c.Name] = true
	}
	return nil
}

func cloneLayout(l *TeaserLayout) *TeaserLayout {
	if l == nil {
		return nil
	}
	x := clone(*l)
	return &x
}

// DefaultTeaserLayout returns a full-frame preserve-scene layout.
func DefaultTeaserLayout() *TeaserLayout {
	return &TeaserLayout{Mode: TeaserLayoutPreserveScene}
}
