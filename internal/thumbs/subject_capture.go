package thumbs

import (
	"context"
	"errors"
	"image"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/poster"
)

// SubjectCapturer reads one matte from an already installed segmenter.
// Render does not call it. A missing capturer does not change the thumbnail.
type SubjectCapturer interface {
	SubjectMaskForCrop(ctx context.Context, videoID string, t float64, crop []float64) (image.Image, error)
}

// CaptureSubjectMask stores one matte PNG and points the frame at it.
// The segmenter install error is returned unchanged and the spec is not written.
func (s *Service) CaptureSubjectMask(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int) (Thumbnail, error) {
	if s == nil || s.capturer == nil || s.library == nil {
		return Thumbnail{}, errors.New("subject matte is unavailable")
	}
	current, err := s.loadAuthorized(ctx, a, id)
	if err != nil {
		return Thumbnail{}, err
	}
	if rev != nil && *rev != current.Rev {
		return Thumbnail{}, &ConflictError{CurrentRev: current.Rev, LastEditor: current.LastEditor}
	}
	if err := s.validateProjectSources(ctx, a.UserID, current.ProjectID, current.Spec); err != nil {
		return Thumbnail{}, err
	}
	spec, err := poster.ParseSpec(current.Spec)
	if err != nil {
		return Thumbnail{}, err
	}
	if index < 0 || index >= len(spec.Layers) || spec.Layers[index].Type != "frame" {
		return Thumbnail{}, errors.New("layer is not a frame")
	}
	if spec.Layers[index].Locked {
		return Thumbnail{}, errors.New("layer is locked")
	}
	videoID := spec.Layers[index].Video
	if videoID == "" {
		videoID = spec.Video
	}
	matte, err := s.capturer.SubjectMaskForCrop(ctx, videoID, spec.Layers[index].T, spec.Layers[index].Crop)
	if err != nil {
		return Thumbnail{}, err
	}
	// Pin the frame revision sampled above and keep the old matte available
	// to concurrent renders and undo history.
	return s.editLayer(ctx, a, id, &current.Rev, index, "capture_subject_mask", "Stored subject mask", func(layer map[string]any) error {
		if layer["type"] != "frame" {
			return errors.New("layer is not a frame")
		}
		if locked, _ := layer["locked"].(bool); locked {
			return errors.New("layer is locked")
		}
		maskID := uuid.NewString()
		if err := s.library.WriteMask(maskID, matte); err != nil {
			return err
		}
		layer["mask"] = "subject"
		layer["mask_asset_id"] = maskID
		return nil
	})
}

// SetLayerMask points a frame at a stored matte or a loose crop.
func (s *Service) SetLayerMask(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, mask, maskAssetID string) (Thumbnail, error) {
	mask = strings.TrimSpace(mask)
	if mask != "" && mask != "face" && mask != "subject" {
		return Thumbnail{}, errors.New("mask must be empty, face, or subject")
	}
	return s.editLayer(ctx, a, id, rev, index, "set_mask", "Set thumbnail mask", func(layer map[string]any) error {
		if layer["type"] != "frame" {
			return errors.New("layer is not a frame")
		}
		if locked, _ := layer["locked"].(bool); locked {
			return errors.New("layer is locked")
		}
		layer["mask"] = mask
		if mask == "subject" {
			if strings.TrimSpace(maskAssetID) == "" {
				return errors.New("stored subject mask is unavailable")
			}
			layer["mask_asset_id"] = strings.TrimSpace(maskAssetID)
		}
		return nil
	})
}

// SetLayerLocked locks or unlocks one layer. Geometry stays on its own request.
func (s *Service) SetLayerLocked(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, locked bool) (Thumbnail, error) {
	return s.PatchLayer(ctx, a, id, rev, index, LayerPatch{Locked: &locked})
}

// SetLayerVisible shows or hides one layer without moving it.
func (s *Service) SetLayerVisible(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, visible bool) (Thumbnail, error) {
	return s.PatchLayer(ctx, a, id, rev, index, LayerPatch{Visible: &visible})
}
