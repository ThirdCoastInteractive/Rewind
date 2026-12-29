package vision

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"strings"

	"thirdcoast.systems/rewind/internal/poster"
)

// FaceFrameSource fetches one exact frame as JPEG without changing its timestamp.
type FaceFrameSource interface {
	FaceFrame(context.Context, string, float64) ([]byte, error)
}

// FaceProvider adapts an installed detector and exact-frame source to poster's safe-zone API.
// Ready must verify/register the explicitly installed model before inference.
type FaceProvider struct {
	Client *Client
	Source FaceFrameSource
	Ready  func(context.Context) error
}

// Faces returns detections in the fixed 1920x1080 crop-reference coordinate system.
func (p FaceProvider) Faces(ctx context.Context, videoID string, sourceT float64) ([]poster.Face, error) {
	if p.Client == nil || strings.TrimSpace(p.Client.URL) == "" {
		return nil, fmt.Errorf("face detection unavailable: vision service is not configured")
	}
	if p.Source == nil || p.Ready == nil {
		return nil, fmt.Errorf("face detection unavailable: exact-frame source or model readiness check is missing")
	}
	if err := p.Ready(ctx); err != nil {
		return nil, fmt.Errorf("face detection unavailable: %w", err)
	}
	frame, err := p.Source.FaceFrame(ctx, videoID, sourceT)
	if err != nil {
		return nil, fmt.Errorf("grab exact face frame: %w", err)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(frame))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return nil, fmt.Errorf("invalid JPEG from exact-frame source")
	}
	out, err := p.Client.DetectFaces(ctx, frame)
	if err != nil {
		return nil, err
	}
	width, height := out.Width, out.Height
	if width == 0 {
		width = config.Width
	}
	if height == 0 {
		height = config.Height
	}
	if width != config.Width || height != config.Height {
		return nil, fmt.Errorf("face detector dimensions do not match source frame")
	}
	faces := make([]poster.Face, 0, len(out.Faces))
	for _, face := range out.Faces {
		b := face.Box
		x1, ok1 := b["x1"]
		y1, ok2 := b["y1"]
		x2, ok3 := b["x2"]
		y2, ok4 := b["y2"]
		if !ok1 || !ok2 || !ok3 || !ok4 || x1 < 0 || y1 < 0 || x2 <= x1 || y2 <= y1 || x2 > width || y2 > height {
			return nil, fmt.Errorf("face detector returned invalid box")
		}
		faces = append(faces, poster.Face{X: float64(x1) * 1920 / float64(width), Y: float64(y1) * 1080 / float64(height), W: float64(x2-x1) * 1920 / float64(width), H: float64(y2-y1) * 1080 / float64(height)})
	}
	return faces, nil
}
