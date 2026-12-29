package poster

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"regexp"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
)

// SVGReader loads one library drawing. The bytes are not stored in the spec.
type SVGReader interface {
	ReadSVG(ctx context.Context, source, id string) ([]byte, error)
}

var svgIDPattern = regexp.MustCompile(`^[0-9]{1,12}$`)

func validateSVGLayer(i int, l Layer) error {
	if l.Type != "svg" {
		return fmt.Errorf("layer %d: unsupported type %q", i, l.Type)
	}
	if l.SVGSource != "freesvg" {
		return fmt.Errorf("layer %d: svg source must be freesvg", i)
	}
	if !svgIDPattern.MatchString(l.SVGID) {
		return fmt.Errorf("layer %d: svg id must be digits", i)
	}
	if len(l.Box) != 4 {
		return fmt.Errorf("layer %d: svg requires box [x,y,w,h]", i)
	}
	if l.Rotate < -6 || l.Rotate > 8 {
		return fmt.Errorf("layer %d: rotate must be from -6 to 8", i)
	}
	return nil
}

// RasterizeSVG paints an SVG at the sticker box size in pixels.
// The caller composites that image onto the JPEG canvas. No PNG is written.
func RasterizeSVG(src []byte, w, h int) (*image.RGBA, error) {
	if w < 1 || h < 1 || w > 8192 || h > 8192 {
		return nil, errors.New("svg box is out of range")
	}
	icon, err := oksvg.ReadIconStream(bytes.NewReader(src))
	if err != nil || icon == nil || icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
		return nil, errors.New("svg could not be read")
	}
	icon.SetTarget(0, 0, float64(w), float64(h))
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	scanner := rasterx.NewScannerGV(w, h, dst, dst.Bounds())
	icon.Draw(rasterx.NewDasher(w, h, scanner), 1)
	return dst, nil
}

// paintSVGLayer draws one sticker. Rotate 0 stays upright; sticker-pop tilt is not applied.
func paintSVGLayer(ctx context.Context, canvas *image.RGBA, s Spec, i int, l Layer) error {
	if s.SVGs == nil {
		return fmt.Errorf("layer %d: svg source is required", i)
	}
	box := rect(l.Box)
	if box.Empty() {
		return fmt.Errorf("layer %d: svg box is empty", i)
	}
	body, err := s.SVGs.ReadSVG(ctx, l.SVGSource, l.SVGID)
	if err != nil {
		return fmt.Errorf("layer %d: %w", i, err)
	}
	fitted, err := RasterizeSVG(body, box.Dx(), box.Dy())
	if err != nil {
		return fmt.Errorf("layer %d: %w", i, err)
	}
	placeStraightOrTilted(canvas, fitted, box, l.Rotate)
	return nil
}
