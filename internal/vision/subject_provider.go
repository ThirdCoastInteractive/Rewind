package vision

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"strings"

	"thirdcoast.systems/rewind/internal/poster"
)

// SubjectFrameSource fetches one exact frame as JPEG without changing its timestamp.
// The JPEG is the same frame the poster paints, so the mask lines up with that crop.
type SubjectFrameSource interface {
	SubjectFrame(context.Context, string, float64) ([]byte, error)
}

// SubjectMaskProvider requests the person mask for one exact frame.
// A missing segmenter error from Client is returned unchanged, including the
// install step. The grayscale coverage is stored in alpha because the poster
// cutout reads alpha. It does not substitute a face ellipse.
type SubjectMaskProvider struct {
	Client *Client
	Source SubjectFrameSource
}

// SubjectMask returns the person mask for videoID at t.
func (p SubjectMaskProvider) SubjectMask(ctx context.Context, videoID string, t float64) (image.Image, error) {
	return p.SubjectMaskForCrop(ctx, videoID, t, nil)
}

// SubjectMaskForCrop segments the visible source rectangle at model resolution
// and stores its alpha in full-frame coordinates, as the poster renderer expects.
func (p SubjectMaskProvider) SubjectMaskForCrop(ctx context.Context, videoID string, t float64, crop []float64) (image.Image, error) {
	if p.Client == nil || strings.TrimSpace(p.Client.URL) == "" {
		return nil, fmt.Errorf("waiting_model: VISION_URL is not configured")
	}
	if p.Source == nil {
		return nil, errors.New("subject mask unavailable")
	}
	frame, err := p.Source.SubjectFrame(ctx, videoID, t)
	if err != nil {
		return nil, fmt.Errorf("grab exact subject frame: %w", err)
	}
	var bounds, region image.Rectangle
	if len(crop) == 4 {
		img, err := jpeg.Decode(bytes.NewReader(frame))
		if err != nil {
			return nil, fmt.Errorf("decode subject frame: %w", err)
		}
		bounds = img.Bounds()
		region = poster.CropBounds(bounds, crop)
		if region != bounds {
			sub := image.NewRGBA(image.Rect(0, 0, region.Dx(), region.Dy()))
			draw.Draw(sub, sub.Bounds(), img, region.Min, draw.Src)
			var encoded bytes.Buffer
			if err := jpeg.Encode(&encoded, sub, &jpeg.Options{Quality: 95}); err != nil {
				return nil, err
			}
			frame = encoded.Bytes()
		}
	}
	mask, err := p.Client.SubjectMask(ctx, videoID, t, frame)
	if err != nil {
		return nil, err
	}
	src, err := png.Decode(bytes.NewReader(mask.PNG))
	if err != nil {
		return nil, fmt.Errorf("decode subject mask: %w", err)
	}
	b := src.Bounds()
	if bounds.Empty() {
		bounds, region = b, b
	}
	if b.Dx() != region.Dx() || b.Dy() != region.Dy() {
		return nil, fmt.Errorf("subject mask dimensions do not match the frame")
	}
	out := image.NewRGBA(bounds)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			cover := grayCoverage(src.At(x, y))
			// Premultiply so the poster scaler keeps the coverage in alpha.
			out.SetRGBA(region.Min.X+x-b.Min.X, region.Min.Y+y-b.Min.Y, color.RGBA{R: cover, G: cover, B: cover, A: cover})
		}
	}
	return out, nil
}

func grayCoverage(c color.Color) uint8 {
	switch v := c.(type) {
	case color.Gray:
		return v.Y
	case color.Gray16:
		return uint8(v.Y >> 8)
	default:
		r, _, _, _ := c.RGBA()
		return uint8(r >> 8)
	}
}
