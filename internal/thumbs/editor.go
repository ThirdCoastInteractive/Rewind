package thumbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/poster"
)

// LayerPatch is the typed, atomic edit surface shared by browser and MCP
// editors. A single request can combine geometry and text sizing without
// creating intermediate revisions.
type LayerPatch struct {
	Action         string            `json:"action,omitempty"`
	To             *int              `json:"to,omitempty"`
	Box            []float64         `json:"box,omitempty"`
	XY             []float64         `json:"xy,omitempty"`
	Crop           []float64         `json:"crop,omitempty"`
	ResetCrop      bool              `json:"reset_crop,omitempty"`
	Words          any               `json:"words,omitempty"`
	Size           *float64          `json:"size,omitempty"`
	MaxW           *float64          `json:"maxw,omitempty"`
	Time           *float64          `json:"t,omitempty"`
	Video          string            `json:"video,omitempty"`
	ColorKey       string            `json:"colour_key,omitempty"`
	Snap           bool              `json:"snap,omitempty"`
	Place          *poster.Placement `json:"place,omitempty"`
	ClearPlacement bool              `json:"clear_placement,omitempty"`
	Mask           *string           `json:"mask,omitempty"`
	HeadScale      *float64          `json:"head_scale,omitempty"`
	BodyScale      *float64          `json:"body_scale,omitempty"`
	Pop            *string           `json:"pop,omitempty"`
	FaceIndex      *int              `json:"face_index,omitempty"`
	Visible        *bool             `json:"visible,omitempty"`
	Locked         *bool             `json:"locked,omitempty"`
	Opacity        *float64          `json:"opacity,omitempty"`
	Rotate         *float64          `json:"rotate,omitempty"`
	Group          *string           `json:"group,omitempty"`
}

// PatchLayer applies a set of related layer edits in one revision/history
// transaction. The caller must authorize the actor and provide the expected
// revision as it does for the other Service mutations.
func (s *Service) PatchLayer(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, patch LayerPatch) (Thumbnail, error) {
	if patch.Action == "delete" {
		return s.DeleteLayer(ctx, a, id, rev, index)
	}
	if patch.Action == "reorder" {
		if patch.To == nil {
			return Thumbnail{}, errors.New("reorder target is required")
		}
		return s.ReorderLayer(ctx, a, id, rev, index, *patch.To)
	}
	if len(patch.Box) != 0 && len(patch.Box) != 4 || len(patch.XY) != 0 && len(patch.XY) != 2 || len(patch.Crop) != 0 && len(patch.Crop) != 4 {
		return Thumbnail{}, errors.New("box/crop requires four values and xy requires two")
	}
	if len(patch.Box)+len(patch.XY)+len(patch.Crop) == 0 && patch.Words == nil && patch.Size == nil && patch.MaxW == nil && patch.Time == nil && patch.Video == "" && patch.ColorKey == "" && patch.Place == nil && !patch.ClearPlacement && !patch.ResetCrop && !patch.hasFrameEffect() && !patch.hasLayerChrome() {
		return Thumbnail{}, errors.New("empty thumbnail layer patch")
	}
	var current Thumbnail
	var err error
	if patch.Place != nil {
		current, err = s.loadAuthorized(ctx, a, id)
		if err != nil {
			return Thumbnail{}, err
		}
	}
	var snapped []string
	t, err := s.Mutate(ctx, a, id, rev, "patch_layer", "Edited thumbnail layer", func(raw map[string]any) error {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		spec, err := poster.ParseSpec(encoded)
		if err != nil {
			return err
		}
		if index < 0 || index >= len(spec.Layers) {
			return errors.New("layer index out of range")
		}
		layer := &spec.Layers[index]
		if err = rejectLockedLayer(layer.Locked, patch); err != nil {
			return err
		}
		if patch.Visible != nil {
			layer.Visible = patch.Visible
		}
		if patch.Locked != nil {
			layer.Locked = *patch.Locked
		}
		if patch.Group != nil {
			layer.Group = *patch.Group
		}
		if patch.Opacity != nil {
			layer.Opacity = *patch.Opacity
		}
		if patch.Rotate != nil {
			layer.Rotate = *patch.Rotate
		}
		if patch.ClearPlacement {
			layer.Place = nil
		}
		if len(patch.Box) == 4 {
			if patch.Place == nil {
				layer.Place = nil
			}
			layer.Box = append([]float64(nil), patch.Box...)
			if layer.Type == "text" && len(layer.XY) == 2 {
				switch layer.Anchor {
				case "left":
					layer.XY[0] = patch.Box[0]
				case "right":
					layer.XY[0] = patch.Box[0] + patch.Box[2]
				default:
					layer.XY[0] = patch.Box[0] + patch.Box[2]/2
				}
				layer.XY[1] = patch.Box[1]
			}
		}
		if len(patch.XY) == 2 {
			if layer.Type != "text" {
				return errors.New("xy can only be applied to text layers")
			}
			layer.XY = append([]float64(nil), patch.XY...)
			if patch.Place == nil {
				layer.Place = nil
			}
		}
		if patch.Place != nil {
			layer.Place = patch.Place
			otherPlaces := make([]*poster.Placement, len(spec.Layers))
			for i := range spec.Layers {
				if i != index {
					otherPlaces[i] = spec.Layers[i].Place
					spec.Layers[i].Place = nil
				}
			}
			if err = s.ResolveProjectPlacements(ctx, a.UserID, current.ProjectID, &spec); err != nil {
				return err
			}
			for i, place := range otherPlaces {
				if i != index {
					spec.Layers[i].Place = place
				}
			}
			layer = &spec.Layers[index]
		}
		if len(patch.Crop) == 4 {
			if layer.Type != "frame" {
				return errors.New("crop can only be applied to frame layers")
			}
			layer.Crop = append([]float64(nil), patch.Crop...)
			layer.CropFocus = nil
		}
		if patch.ResetCrop {
			if layer.Type != "frame" {
				return errors.New("crop can only be reset on frame layers")
			}
			layer.Crop = nil
			layer.CropFocus = nil
		}
		if patch.Words != nil || patch.Size != nil || patch.MaxW != nil {
			if layer.Type != "text" {
				return errors.New("text attributes can only be applied to text layers")
			}
			if patch.Words != nil {
				b, err := json.Marshal(patch.Words)
				if err != nil {
					return err
				}
				if err = json.Unmarshal(b, &layer.Words); err != nil {
					return fmt.Errorf("invalid text words: %w", err)
				}
			}
			if patch.Size != nil {
				layer.Size = *patch.Size
			}
			if patch.MaxW != nil {
				layer.MaxW = *patch.MaxW
			}
		}
		if patch.Time != nil {
			if layer.Type != "frame" {
				return errors.New("time can only be applied to frame layers")
			}
			layer.T = *patch.Time
		}
		if patch.Video != "" {
			if layer.Type != "frame" {
				return errors.New("source can only be applied to frame layers")
			}
			layer.Video = patch.Video
		}
		if patch.ColorKey != "" {
			if layer.Type != "text" {
				return errors.New("color key can only be applied to text layers")
			}
			if len(layer.Words) == 0 {
				return errors.New("text layer has no words to color")
			}
			for i := range layer.Words {
				colorKey := patch.ColorKey
				layer.Words[i][1] = &colorKey
			}
		}
		if patch.Mask != nil || patch.HeadScale != nil || patch.BodyScale != nil || patch.FaceIndex != nil {
			if err = applyBobblePatch(&spec, index, patch); err != nil {
				return err
			}
		}
		if patch.Snap {
			snapped = snapLayer(&spec, index)
		}
		if patch.Pop != nil {
			if err = SetFramePop(&spec, index, *patch.Pop); err != nil {
				return err
			}
		}
		if err = poster.ValidateSpec(spec); err != nil {
			return err
		}
		out, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		var normalized map[string]any
		if err = json.Unmarshal(out, &normalized); err != nil {
			return err
		}
		for key := range raw {
			delete(raw, key)
		}
		for key, value := range normalized {
			raw[key] = value
		}
		return nil
	})
	t.SnappedTo = snapped
	return t, err
}

// RepairSafeZone moves text, bordered panels, and photo frames into the 9:16
// safe zone. It requires current face observations and records one undoable
// revision when the spec changes. An already safe spec is left as it is.
func (s *Service) RepairSafeZone(ctx context.Context, a Actor, id pgtype.UUID, rev *int) (Thumbnail, error) {
	current, err := s.loadAuthorized(ctx, a, id)
	if err != nil {
		return Thumbnail{}, err
	}
	if rev != nil && *rev != current.Rev {
		return Thumbnail{}, &ConflictError{CurrentRev: current.Rev, LastEditor: current.LastEditor}
	}
	if err = s.validateProjectSources(ctx, a.UserID, current.ProjectID, current.Spec); err != nil {
		return Thumbnail{}, err
	}
	next, changed, err := s.tryNudge(ctx, current.Spec)
	if err != nil {
		return Thumbnail{}, err
	}
	if !changed {
		return current, nil
	}
	expected := current.Rev
	return s.Mutate(ctx, a, id, &expected, "repair_safe_zone", "Nudged into the Shorts safe zone", replaceSpec(next))
}

// tryNudge returns the spec with Shorts text and faces moved into the safe
// zone. changed is false when the spec is not a short, already fits, or the
// nudge cannot fix it. err reports missing face observations and a layout the
// nudge cannot bring inside the zone.
func (s *Service) tryNudge(ctx context.Context, raw []byte) ([]byte, bool, error) {
	if IsEditorStub(raw) {
		return raw, false, nil
	}
	var spec poster.Spec
	if err := json.Unmarshal(raw, &spec); err != nil || len(spec.Size) != 2 || spec.Size[0] != 1080 || spec.Size[1] != 1920 {
		return raw, false, nil
	}
	renderer, ok := s.renderer.(PosterRenderer)
	if !ok || renderer.faceProvider() == nil || renderer.Frames == nil {
		return raw, false, errors.New("safe-zone nudge requires current face observations")
	}
	faces := make([][]poster.Face, len(spec.Layers))
	images := make([]image.Image, len(spec.Layers))
	for i, layer := range spec.Layers {
		if layer.Type != "frame" {
			continue
		}
		video := layer.Video
		if video == "" {
			video = spec.Video
		}
		if video == "" {
			continue
		}
		observed, err := renderer.faceProvider().Faces(ctx, video, layer.T)
		if err != nil {
			return raw, false, fmt.Errorf("face observations unavailable for layer %d: %w", i, err)
		}
		frame, err := renderer.Frames.Grab(ctx, video, layer.T, 1920)
		if err != nil {
			return raw, false, fmt.Errorf("source frame unavailable for layer %d: %w", i, err)
		}
		faces[i] = observed
		images[i] = frame
	}
	fixed, err := poster.NudgeShortSpec(spec, faces, images)
	if err != nil {
		return raw, false, err
	}
	if !geometryChanged(spec, fixed) {
		return raw, false, nil
	}
	merged, err := mergeNudgedLayers(raw, fixed)
	if err != nil {
		return raw, false, err
	}
	return merged, true, nil
}

func replaceSpec(raw []byte) func(map[string]any) error {
	return func(spec map[string]any) error {
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return err
		}
		for key := range spec {
			delete(spec, key)
		}
		for key, value := range doc {
			spec[key] = value
		}
		return nil
	}
}

func geometryChanged(before, after poster.Spec) bool {
	if len(before.Layers) != len(after.Layers) {
		return true
	}
	for i := range before.Layers {
		if !floatSliceNear(before.Layers[i].Box, after.Layers[i].Box) || !floatSliceNear(before.Layers[i].XY, after.Layers[i].XY) {
			return true
		}
		delta := before.Layers[i].Size - after.Layers[i].Size
		if delta < -0.05 || delta > 0.05 {
			return true
		}
	}
	return false
}

func floatSliceNear(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		delta := a[i] - b[i]
		if delta < -0.05 || delta > 0.05 {
			return false
		}
	}
	return true
}

func mergeNudgedLayers(raw []byte, fixed poster.Spec) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	layers, _ := doc["layers"].([]any)
	if len(layers) != len(fixed.Layers) {
		return nil, errors.New("nudged thumbnail changed the layer count")
	}
	for i, layer := range fixed.Layers {
		item, ok := layers[i].(map[string]any)
		if !ok {
			return nil, errors.New("nudged thumbnail layer is not an object")
		}
		if len(layer.Box) == 4 {
			item["box"] = layer.Box
		}
		if len(layer.XY) == 2 {
			item["xy"] = layer.XY
		}
		if layer.Size > 0 {
			item["size"] = layer.Size
		}
	}
	return json.Marshal(doc)
}
