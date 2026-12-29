package poster

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
)

// layerShown reports whether a layer paints. Omitted visible means shown.
func layerShown(l Layer) bool {
	return l.Visible == nil || *l.Visible
}

// photographicFrame reports a real photo layer. Generated people are rejected.
func photographicFrame(l Layer) bool {
	return strings.EqualFold(l.Type, "frame")
}

// paintPhotographicFrame paints an ungraded photo. A rim is only the pixels
// outside the subject alpha, then the original photo is drawn over it.
func paintPhotographicFrame(ctx context.Context, canvas *image.RGBA, fitted *image.RGBA, box image.Rectangle, l Layer, crop []float64, src image.Image, provider FrameProvider, videoID string, masks MaskReader) error {
	var cut *image.RGBA
	var err error
	if frameNeedsCutout(l) {
		cut, err = frameCutout(ctx, canvas.Bounds(), fitted, box, l, crop, src, provider, videoID, masks)
		if err != nil {
			return err
		}
	} else {
		cut = image.NewRGBA(canvas.Bounds())
		if l.Rotate != 0 {
			placeStraightOrTilted(cut, fitted, box, l.Rotate)
		} else if fitted != nil && !box.Empty() {
			draw.Draw(cut, box, fitted, fitted.Bounds().Min, draw.Src)
		}
	}
	if cut == nil {
		return nil
	}
	if strings.TrimSpace(l.Border) != "" && l.BorderW > 0 {
		paintOutsideRim(canvas, cut, parseHex(l.Border, color.NRGBA{0, 255, 255, 255}), int(math.Round(l.BorderW)))
	}
	draw.Draw(canvas, canvas.Bounds(), cut, cut.Bounds().Min, draw.Over)
	return nil
}

// paintOutsideRim paints color where the dilated subject extends and the
// subject itself is transparent. Opaque subject pixels are left untouched.
func paintOutsideRim(dst *image.RGBA, subject *image.RGBA, col color.NRGBA, radius int) {
	if dst == nil || subject == nil || radius < 1 {
		return
	}
	mask := alphaOf(subject)
	grown := dilateMask(mask, radius)
	b := subject.Bounds()
	gb := grown.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if subject.RGBAAt(x, y).A != 0 {
				continue
			}
			gx, gy := gb.Min.X+x-b.Min.X, gb.Min.Y+y-b.Min.Y
			if !image.Pt(gx, gy).In(gb) {
				continue
			}
			ga := grown.AlphaAt(gx, gy).A
			if ga == 0 {
				continue
			}
			if !image.Pt(x, y).In(dst.Bounds()) {
				continue
			}
			dst.SetRGBA(x, y, color.RGBA{R: col.R, G: col.G, B: col.B, A: ga})
		}
	}
}

// paintPlate cover-fits a generated background. It does not grade or blur.
func paintPlate(canvas *image.RGBA, src image.Image) {
	if canvas == nil || src == nil {
		return
	}
	fitted := fitImage(src, canvas.Bounds().Dx(), canvas.Bounds().Dy(), 0.5, 0.5, "cover")
	draw.Draw(canvas, canvas.Bounds(), fitted, fitted.Bounds().Min, draw.Src)
}

// paintClipart draws one pinned PNG with optional rotation and opacity.
// A fully transparent pixel leaves the canvas unchanged.
func paintClipart(canvas *image.RGBA, src image.Image, l Layer) {
	if canvas == nil || src == nil || len(l.Box) != 4 {
		return
	}
	box := rect(l.Box)
	if box.Empty() {
		return
	}
	fitted := fitImage(src, box.Dx(), box.Dy(), 0.5, 0.5, "contain")
	placed := image.NewRGBA(canvas.Bounds())
	draw.Draw(placed, box, fitted, fitted.Bounds().Min, draw.Over)
	if l.Opacity > 0 && l.Opacity < 1 {
		scaleAlpha(placed, l.Opacity)
	}
	if l.Rotate != 0 {
		placed = rotateCutout(placed, box, l.Rotate)
	}
	draw.Draw(canvas, canvas.Bounds(), placed, placed.Bounds().Min, draw.Over)
}

func scaleAlpha(img *image.RGBA, opacity float64) {
	if img == nil {
		return
	}
	factor := opacity
	if factor < 0 {
		factor = 0
	}
	if factor > 1 {
		factor = 1
	}
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(float64(img.Pix[i]) * factor)
	}
}

func openLibrary(ctx context.Context, s Spec, l Layer) (image.Image, error) {
	if s.Library == nil || strings.TrimSpace(l.LibraryVersionID) == "" {
		return nil, errors.New("library image is unavailable")
	}
	img, err := s.Library.Open(ctx, strings.TrimSpace(l.LibraryVersionID))
	if err != nil {
		return nil, fmt.Errorf("library image: %w", err)
	}
	if img == nil {
		return nil, errors.New("library image is unavailable")
	}
	return img, nil
}
