package stitch_api

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"thirdcoast.systems/rewind/internal/stitch"
)

// overlayFromForm accepts the workspace's human-scale seconds and percent fields
// and keeps the raw field names working for older clients.
// x/y/width/height percent values are a percent of the canvas and are stored
// as pixels. Raw x/y/width/height are already pixels. Opacity percent is the
// 0–1 opacity and does not use the canvas.
func overlayFromForm(form url.Values, canvasWidth, canvasHeight int) (stitch.Overlay, error) {
	value := func(key string) (float64, error) {
		parsed, err := parseFinite(form.Get(key))
		if err != nil {
			return 0, fmt.Errorf("%s: %w", key, err)
		}
		return parsed, nil
	}
	secondsOrUS := func(secondsKey, usKey string) (int64, error) {
		if form.Has(secondsKey) {
			seconds, err := value(secondsKey)
			if err != nil {
				return 0, err
			}
			if seconds < 0 || seconds*1e6 >= float64(math.MaxInt64) {
				return 0, fmt.Errorf("%s is out of range", secondsKey)
			}
			return int64(math.Round(seconds * 1e6)), nil
		}
		parsed, err := strconv.ParseInt(form.Get(usKey), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", usKey, err)
		}
		return parsed, nil
	}
	unitValue := func(percentKey, rawKey string) (float64, error) {
		if form.Has(percentKey) {
			parsed, err := value(percentKey)
			if err != nil {
				return 0, err
			}
			return parsed / 100, nil
		}
		return value(rawKey)
	}
	canvasWidth, canvasHeight = overlayFormCanvas(canvasWidth, canvasHeight)
	geometry := func(percentKey, rawKey string, canvas int) (float64, error) {
		if form.Has(percentKey) {
			parsed, err := value(percentKey)
			if err != nil {
				return 0, err
			}
			return parsed / 100 * float64(canvas), nil
		}
		return value(rawKey)
	}
	var overlay stitch.Overlay
	overlay.ID, overlay.Kind = form.Get("target_id"), form.Get("kind")
	overlay.Text, overlay.AssetID = form.Get("text"), form.Get("asset_id")
	overlay.Color, overlay.Background, overlay.Font = form.Get("color"), form.Get("background"), form.Get("font")
	var err error
	if overlay.StartUS, err = secondsOrUS("start_seconds", "start_us"); err != nil {
		return stitch.Overlay{}, err
	}
	if overlay.EndUS, err = secondsOrUS("end_seconds", "end_us"); err != nil {
		return stitch.Overlay{}, err
	}
	// Only consume controls used by the selected kind. Hidden fields can
	// still contain an unfinished edit after switching the layer type.
	if overlay.Kind == "polygon" || overlay.Kind == "freehand" {
		if overlay.Points, err = overlayPointsFromForm(form.Get("points")); err != nil {
			return stitch.Overlay{}, err
		}
	}
	if overlay.Kind == "polygon" {
		if err = overlay.FitPolygonBounds(); err != nil {
			return stitch.Overlay{}, err
		}
	} else {
		if overlay.X, err = geometry("x_percent", "x", canvasWidth); err != nil {
			return stitch.Overlay{}, err
		}
		if overlay.Y, err = geometry("y_percent", "y", canvasHeight); err != nil {
			return stitch.Overlay{}, err
		}
		if overlay.Width, err = geometry("width_percent", "width", canvasWidth); err != nil {
			return stitch.Overlay{}, err
		}
		if overlay.Height, err = geometry("height_percent", "height", canvasHeight); err != nil {
			return stitch.Overlay{}, err
		}
	}
	if overlay.Opacity, err = unitValue("opacity_percent", "opacity"); err != nil {
		return stitch.Overlay{}, err
	}
	if overlay.FontSize, err = value("font_size"); err != nil {
		return stitch.Overlay{}, err
	}
	if overlay.Z, err = strconv.Atoi(form.Get("z")); err != nil {
		return stitch.Overlay{}, fmt.Errorf("z: %w", err)
	}
	if overlay.Visible, err = strconv.ParseBool(form.Get("visible")); err != nil {
		return stitch.Overlay{}, fmt.Errorf("visible: %w", err)
	}
	switch overlay.Kind {
	case "rectangle", "rect", "ellipse", "polygon":
		overlay.Effect = strings.ToLower(strings.TrimSpace(form.Get("effect")))
	}
	if overlay.Effect == "" {
		if overlay.Rotation, err = value("rotation"); err != nil {
			return stitch.Overlay{}, err
		}
		return overlay, nil
	}
	if raw := strings.TrimSpace(form.Get("amount")); raw != "" && overlay.Effect != "delogo" {
		if overlay.Amount, err = parseFinite(raw); err != nil {
			return stitch.Overlay{}, fmt.Errorf("amount: %w", err)
		}
	}
	if overlay.Keyframes, err = overlayKeyframesFromForm(form.Get("keyframes")); err != nil {
		return stitch.Overlay{}, err
	}
	return overlay, nil
}

func overlayPointsFromForm(raw string) ([]stitch.Point, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var points []stitch.Point
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		left, right, ok := splitOverlayPoint(line)
		if !ok {
			return nil, fmt.Errorf("points: bad line %q", line)
		}
		x, errX := parseFinite(left)
		y, errY := parseFinite(right)
		if errX != nil || errY != nil {
			return nil, fmt.Errorf("points: bad line %q", line)
		}
		points = append(points, stitch.Point{X: x, Y: y})
	}
	if len(points) == 0 {
		return nil, nil
	}
	return points, nil
}

func splitOverlayPoint(line string) (string, string, bool) {
	if strings.Contains(line, ",") {
		parts := strings.Split(line, ",")
		if len(parts) != 2 {
			return "", "", false
		}
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
	}
	parts := strings.Fields(line)
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func overlayKeyframesFromForm(raw string) ([]stitch.OverlayKeyframe, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var frames []stitch.OverlayKeyframe
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) != 3 {
			return nil, fmt.Errorf("keyframes: bad line %q", line)
		}
		seconds, errS := parseFinite(parts[0])
		x, errX := parseFinite(parts[1])
		y, errY := parseFinite(parts[2])
		if errS != nil || errX != nil || errY != nil || seconds < 0 || seconds*1e6 >= float64(math.MaxInt64) {
			return nil, fmt.Errorf("keyframes: bad line %q", line)
		}
		frames = append(frames, stitch.OverlayKeyframe{
			AtUS: int64(math.Round(seconds * 1e6)),
			X:    x,
			Y:    y,
		})
	}
	if len(frames) == 0 {
		return nil, nil
	}
	return frames, nil
}

func parseFinite(raw string) (float64, error) {
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		if err == nil {
			err = fmt.Errorf("must be a finite number")
		}
		return 0, err
	}
	return parsed, nil
}

// overlayFormCanvas matches the layer form. An unset canvas uses the live
// preview default. A set canvas, including 1080x1920 or 100x100, is kept.
func overlayFormCanvas(width, height int) (int, int) {
	if width > 0 && height > 0 {
		return width, height
	}
	return 1920, 1080
}
