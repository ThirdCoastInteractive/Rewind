package ffmpeg

import (
	"fmt"
	"math"
)

// PaneRect is the resolved output rectangle for one source crop in a layout.
type PaneRect struct {
	Crop   LayoutCrop
	X      int
	Y      int
	Width  int
	Height int
	Anchor string
}

// CropPlacement returns the normalized CSS placement equivalent to the
// renderer's crop=iw*w:ih*h:iw*x:ih*y followed by cover/contain scaling.
type CropPlacement struct{ Left, Top, Width, Height float64 }

// ResolveCropPlacement computes the source image placement inside a pane after
// applying its normalized crop and cover/contain fit. Its result matches the
// centered crop or letterbox performed by the FFmpeg renderer.
func ResolveCropPlacement(sourceWidth, sourceHeight int, x, y, cropWidth, cropHeight, paneAspect float64, fit string) (CropPlacement, error) {
	if sourceWidth <= 0 || sourceHeight <= 0 || cropWidth <= 0 || cropHeight <= 0 || paneAspect <= 0 {
		return CropPlacement{}, fmt.Errorf("crop placement needs positive source, crop, and pane dimensions")
	}
	cropAspect := float64(sourceWidth) * cropWidth / (float64(sourceHeight) * cropHeight)
	if cropAspect <= 0 {
		return CropPlacement{}, fmt.Errorf("crop placement aspect is invalid")
	}
	factor := 1.0
	if fit == "contain" {
		factor = math.Min(1, cropAspect/paneAspect)
	} else {
		factor = math.Max(1, cropAspect/paneAspect)
	}
	regionHeight := factor * paneAspect / cropAspect
	left := (1-factor)/2 - x*factor/cropWidth
	top := (1-regionHeight)/2 - y*regionHeight/cropHeight
	return CropPlacement{Left: left, Top: top, Width: factor / cropWidth, Height: regionHeight / cropHeight}, nil
}

// CropRegionFilter is the normalized FFmpeg crop expression shared by layout
// construction and crop preview tests.
func CropRegionFilter(x, y, width, height float64) string {
	return fmt.Sprintf("crop=iw*%.6f:ih*%.6f:iw*%.6f:ih*%.6f", width, height, x, y)
}

// ResolveLayoutPanes applies the same output geometry used by the Stitch graph.
func ResolveLayoutPanes(layout *Layout, width, height int) ([]PaneRect, error) {
	if layout == nil {
		return nil, nil
	}
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("layout canvas dimensions must be positive")
	}
	full := func(i int) PaneRect { return PaneRect{Crop: layout.Crops[i], Width: width, Height: height} }
	switch layout.Mode {
	case "single_speaker", "preserve_scene":
		if len(layout.Crops) == 0 {
			return []PaneRect{{Crop: LayoutCrop{Width: 1, Height: 1}, Width: width, Height: height}}, nil
		}
		return []PaneRect{full(0)}, nil
	case "two_speakers":
		if len(layout.Crops) != 2 {
			return nil, fmt.Errorf("two_speakers pane geometry needs two crops")
		}
		top := height / 2
		if split, ok := layoutSplitPercent(layout.Split); ok {
			top = int(math.Round(float64(height) * split / 100))
			if top%2 != 0 {
				top--
			}
		}
		if top < 2 || height-top < 2 {
			return nil, fmt.Errorf("two_speakers pane geometry is too small")
		}
		return []PaneRect{{Crop: layout.Crops[0], Width: width, Height: top}, {Crop: layout.Crops[1], Y: top, Width: width, Height: height - top}}, nil
	case "screen_hosts":
		if len(layout.Crops) != 3 {
			return nil, fmt.Errorf("screen_hosts pane geometry needs three crops")
		}
		screen := height * 62 / 100
		if screen%2 != 0 {
			screen--
		}
		host := height - screen
		left := width / 2
		if screen < 2 || host < 2 || left < 2 || width-left < 2 {
			return nil, fmt.Errorf("screen_hosts pane geometry is too small")
		}
		return []PaneRect{{Crop: layout.Crops[0], Width: width, Height: screen}, {Crop: layout.Crops[1], Y: screen, Width: left, Height: host}, {Crop: layout.Crops[2], X: left, Y: screen, Width: width - left, Height: host}}, nil
	case "picture_in_picture":
		if len(layout.Crops) != 2 {
			return nil, fmt.Errorf("picture_in_picture pane geometry needs two crops")
		}
		inset := width * 32 / 100
		if inset%2 != 0 {
			inset--
		}
		if inset < 2 {
			return nil, fmt.Errorf("picture_in_picture pane width is invalid")
		}
		return []PaneRect{{Crop: layout.Crops[0], Width: width, Height: height}, {Crop: layout.Crops[1], X: width - inset, Width: inset, Anchor: "bottom-right"}}, nil
	default:
		return nil, fmt.Errorf("unknown layout mode %q", layout.Mode)
	}
}
