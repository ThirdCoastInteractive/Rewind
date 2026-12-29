package crops

import (
	"fmt"
	"math"
	"strings"
)

// SplitCropVariant reads "crop:<id>" and an optional "@<scale>" suffix.
// A censor tag must already be removed. scale is "1" when the suffix is absent.
func SplitCropVariant(variant string) (id, scale string, ok bool) {
	if !strings.HasPrefix(variant, "crop:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(variant, "crop:")
	id, scale, found := strings.Cut(rest, "@")
	if id == "" {
		return "", "", false
	}
	if !found || scale == "" {
		scale = "1"
	}
	return id, scale, true
}

// ScaledExportSize is the even pixel size of a crop after export enlargement.
// scale "1" does not apply. "2" and "4" multiply the cropped pixels.
// "frame" fits the crop inside the source frame. The long side stops at 3840.
func ScaledExportSize(videoW, videoH int, crop Crop, scale string) (width, height int, apply bool, err error) {
	switch scale {
	case "", "1":
		return 0, 0, false, nil
	case "2", "4", "frame":
	default:
		return 0, 0, false, fmt.Errorf("invalid crop scale")
	}
	if videoW < 2 || videoH < 2 || crop.Width <= 0 || crop.Height <= 0 {
		return 0, 0, false, fmt.Errorf("crop scale needs video size")
	}
	pw := crop.Width * float64(videoW)
	ph := crop.Height * float64(videoH)
	if pw < 1 || ph < 1 {
		return 0, 0, false, fmt.Errorf("crop scale needs video size")
	}
	mul := 1.0
	switch scale {
	case "2":
		mul = 2
	case "4":
		mul = 4
	default:
		mul = float64(videoW) / pw
		if hmul := float64(videoH) / ph; hmul < mul {
			mul = hmul
		}
		if mul < 1 {
			mul = 1
		}
	}
	tw := pw * mul
	th := ph * mul
	long := math.Max(tw, th)
	if long > 3840 {
		tw *= 3840 / long
		th *= 3840 / long
	}
	return evenDim(tw), evenDim(th), true, nil
}

func evenDim(v float64) int {
	n := int(math.Round(v))
	if n%2 != 0 {
		if float64(n) < v {
			n++
		} else {
			n--
		}
	}
	if n < 2 {
		return 2
	}
	return n
}
