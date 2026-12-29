package thumbs

import (
	"context"
	"errors"
	"math"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/poster"
)

// SetFrameGrade stores saturation and contrast on one frame layer.
// A nil sat or contrast is left unchanged. At least one is required.
// Saturation must be from 0.25 to 2. Zero is rejected because the renderer treats it as unset.
// Contrast must be from 0.5 to 1.8. NaN and Inf are rejected.
func SetFrameGrade(spec *poster.Spec, index int, sat, contrast *float64) error {
	if sat == nil && contrast == nil {
		return errors.New("sat or contrast is required")
	}
	if sat != nil && (*sat == 0 || !finiteIn(*sat, 0.25, 2)) {
		return errors.New("sat must be from 0.25 to 2")
	}
	if contrast != nil && !finiteIn(*contrast, 0.5, 1.8) {
		return errors.New("contrast must be from 0.5 to 1.8")
	}
	layer, err := frameAt(spec, index)
	if err != nil {
		return err
	}
	if sat != nil {
		layer.Sat = *sat
	}
	if contrast != nil {
		layer.Contrast = *contrast
	}
	return poster.ValidateSpec(*spec)
}

// SetFrameBorder stores a border colour and width on one frame layer.
// A nil width defaults to 10. Width 0 clears the border and ignores colour.
// Width must be from 0 to 40. An empty colour defaults to accent.
// Colour must be accent or a #RGB or #RRGGBB hex colour, with an optional leading #.
func SetFrameBorder(spec *poster.Spec, index int, color string, width *float64) error {
	w := 10.0
	if width != nil {
		w = *width
	}
	if !finiteIn(w, 0, 40) {
		return errors.New("border width must be from 0 to 40")
	}
	color = strings.TrimSpace(color)
	if w != 0 {
		if color == "" {
			color = "accent"
		}
		if !validBorderColor(color) {
			return errors.New("border color must be accent or #RGB or #RRGGBB")
		}
	}
	layer, err := frameAt(spec, index)
	if err != nil {
		return err
	}
	if w == 0 {
		layer.Border = ""
		layer.BorderW = 0
		return poster.ValidateSpec(*spec)
	}
	layer.Border = color
	layer.BorderW = w
	return poster.ValidateSpec(*spec)
}

// SetFrameVignette stores whether one frame layer draws a vignette.
func SetFrameVignette(spec *poster.Spec, index int, on bool) error {
	layer, err := frameAt(spec, index)
	if err != nil {
		return err
	}
	layer.Vignette = on
	return poster.ValidateSpec(*spec)
}

// SetFrameShadow stores a frame shadow. On keeps a true pointer.
// Off stores nil so JSON omitempty drops the field.
func SetFrameShadow(spec *poster.Spec, index int, on bool) error {
	layer, err := frameAt(spec, index)
	if err != nil {
		return err
	}
	if on {
		v := true
		layer.Shadow = &v
	} else {
		layer.Shadow = nil
	}
	return poster.ValidateSpec(*spec)
}

// SetFrameTilt stores a frame rotation in degrees.
// The range is -6 to 8. Zero clears the tilt. NaN and Inf are rejected.
func SetFrameTilt(spec *poster.Spec, index int, degrees float64) error {
	if !finiteIn(degrees, -6, 8) {
		return errors.New("rotate must be from -6 to 8")
	}
	layer, err := frameAt(spec, index)
	if err != nil {
		return err
	}
	layer.Rotate = degrees
	return poster.ValidateSpec(*spec)
}

// SetGrade persists saturation and contrast on one thumbnail frame.
func (s *Service) SetGrade(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, sat, contrast *float64) (Thumbnail, error) {
	return s.withPosterSpec(ctx, a, id, rev, "set_grade", "Set thumbnail grade", func(spec *poster.Spec) error {
		return SetFrameGrade(spec, index, sat, contrast)
	})
}

// SetBorder persists a border colour and width on one thumbnail frame.
func (s *Service) SetBorder(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, color string, width *float64) (Thumbnail, error) {
	return s.withPosterSpec(ctx, a, id, rev, "set_border", "Set thumbnail border", func(spec *poster.Spec) error {
		return SetFrameBorder(spec, index, color, width)
	})
}

// SetVignette persists a vignette on one thumbnail frame.
func (s *Service) SetVignette(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, on bool) (Thumbnail, error) {
	return s.withPosterSpec(ctx, a, id, rev, "set_vignette", "Set thumbnail vignette", func(spec *poster.Spec) error {
		return SetFrameVignette(spec, index, on)
	})
}

// SetShadow persists a shadow on one thumbnail frame.
func (s *Service) SetShadow(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, on bool) (Thumbnail, error) {
	return s.withPosterSpec(ctx, a, id, rev, "set_shadow", "Set thumbnail shadow", func(spec *poster.Spec) error {
		return SetFrameShadow(spec, index, on)
	})
}

// SetTilt persists a rotation on one thumbnail frame.
func (s *Service) SetTilt(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, degrees float64) (Thumbnail, error) {
	return s.withPosterSpec(ctx, a, id, rev, "set_tilt", "Set thumbnail tilt", func(spec *poster.Spec) error {
		return SetFrameTilt(spec, index, degrees)
	})
}

func finiteIn(v, lo, hi float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi
}

func validBorderColor(color string) bool {
	if color == "accent" {
		return true
	}
	body := color
	if strings.HasPrefix(body, "#") {
		body = body[1:]
	}
	if len(body) != 3 && len(body) != 6 {
		return false
	}
	for _, r := range body {
		if !isHexDigit(r) {
			return false
		}
	}
	return true
}

func isHexDigit(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F'
}
