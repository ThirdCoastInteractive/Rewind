package thumbs

import (
	"context"
	"errors"
	"math"
	"regexp"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/poster"
)

var stickerID = regexp.MustCompile(`^[0-9]{1,12}$`)

// StickerLibrary fetches one drawing before a thumbnail draft changes.
type StickerLibrary interface {
	Prepare(context.Context, string, string) error
}

// UseStickerLibrary sets the drawing source used by AddSVGSticker.
func (s *Service) UseStickerLibrary(library StickerLibrary) {
	if s == nil {
		return
	}
	s.clipart = library
}

// AppendSVGSticker adds one SVG layer when the spec has fewer than eight.
// A failed validation leaves the spec unchanged.
func AppendSVGSticker(spec *poster.Spec, layer poster.Layer) (int, error) {
	if spec == nil {
		return -1, errors.New("spec is required")
	}
	n := 0
	for _, l := range spec.Layers {
		if l.Type == "svg" {
			n++
		}
	}
	if n >= 8 {
		return -1, errors.New("at most 8 svg layers are allowed")
	}
	spec.Layers = append(spec.Layers, layer)
	if err := poster.ValidateSpec(*spec); err != nil {
		spec.Layers = spec.Layers[:len(spec.Layers)-1]
		return -1, err
	}
	return len(spec.Layers) - 1, nil
}

// AddSVGSticker downloads and parses a drawing, then appends it to the draft.
// A failed fetch does not change the draft.
func (s *Service) AddSVGSticker(ctx context.Context, a Actor, id pgtype.UUID, rev *int, source, svgID string, box []float64, rotate float64) (Thumbnail, int, error) {
	if err := validActor(a); err != nil {
		return Thumbnail{}, -1, err
	}
	if source == "" {
		source = "freesvg"
	}
	if err := stickerArgs(source, svgID, box, rotate); err != nil {
		return Thumbnail{}, -1, err
	}
	if s == nil || s.clipart == nil {
		return Thumbnail{}, -1, errors.New("clipart is unavailable")
	}
	if err := s.clipart.Prepare(ctx, source, svgID); err != nil {
		return Thumbnail{}, -1, err
	}
	layer := poster.Layer{Type: "svg", SVGSource: source, SVGID: svgID, Box: append([]float64(nil), box...), Rotate: rotate}
	index := -1
	thumb, err := s.withPosterSpec(ctx, a, id, rev, "add_svg_sticker", "Added a FreeSVG sticker", func(spec *poster.Spec) error {
		n, err := AppendSVGSticker(spec, layer)
		if err != nil {
			return err
		}
		index = n
		return nil
	})
	if err != nil {
		return Thumbnail{}, -1, err
	}
	return thumb, index, nil
}

func stickerArgs(source, id string, box []float64, rotate float64) error {
	if source != "freesvg" {
		return errors.New("svg source must be freesvg")
	}
	if !stickerID.MatchString(id) {
		return errors.New("svg id must be digits")
	}
	if len(box) != 4 || box[2] <= 0 || box[3] <= 0 {
		return errors.New("svg requires box [x,y,w,h]")
	}
	for _, v := range box {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return errors.New("svg box is not finite")
		}
	}
	if math.IsNaN(rotate) || math.IsInf(rotate, 0) || rotate < -6 || rotate > 8 {
		return errors.New("rotate must be from -6 to 8")
	}
	return nil
}
