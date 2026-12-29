package thumbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/poster"
)

// DefaultBobbleHeadScale is the head scale used when the bobble tool omits one.
const DefaultBobbleHeadScale = 1.85

// CutFrameBackground sets mask on one frame layer.
// mask is face, subject, or empty to keep the photographed background.
// mask subject is stored only after the renderer can read a subject mask.
// A missing mask is refused before the draft changes.
func CutFrameBackground(spec *poster.Spec, index int, mask string) error {
	mask = strings.ToLower(strings.TrimSpace(mask))
	switch mask {
	case "", "face", "subject":
	default:
		return errors.New("mask must be face or subject")
	}
	layer, err := frameAt(spec, index)
	if err != nil {
		return err
	}
	layer.Mask = mask
	return poster.ValidateSpec(*spec)
}

// SetFrameBobblehead sets head_scale and optional body_scale and face_index on one frame layer.
// head_scale 0 or 1 turns the bobble off. The bobble range is 1.15 to 2.4.
// body, when non-nil, is stored. setFace with a nil face clears face_index so the largest face is used.
// setFace false leaves the current face choice unchanged.
func SetFrameBobblehead(spec *poster.Spec, index int, head float64, body *float64, face *int, setFace bool) error {
	if !validBobbleHead(head) {
		return errors.New("head_scale must be 0, 1, or between 1.15 and 2.4")
	}
	if body != nil && !validBobbleBody(*body) {
		return errors.New("body_scale must be 0 or between 0.6 and 1")
	}
	if setFace && face != nil && *face < 0 {
		return errors.New("face_index must be omitted or a nonnegative face index")
	}
	layer, err := frameAt(spec, index)
	if err != nil {
		return err
	}
	layer.HeadScale = head
	if body != nil {
		layer.BodyScale = *body
	}
	if setFace {
		layer.FaceIndex = nil
		if face != nil {
			v := *face
			layer.FaceIndex = &v
		}
	}
	return poster.ValidateSpec(*spec)
}

// SetFramePop applies sticker, shout, float, or pile to one frame layer.
// shout inserts or recolors one accent bar immediately behind that frame.
// pile uses that frame as three copies at head scales 1, 1.45, and 1.9.
// It returns an error instead of adding a fourth frame layer.
func SetFramePop(spec *poster.Spec, index int, pop string) error {
	pop = strings.ToLower(strings.TrimSpace(pop))
	switch pop {
	case "pile":
		return pileFrames(spec, index)
	case "", "sticker", "float", "shout":
	default:
		return errors.New("pop must be sticker, shout, float, or pile")
	}
	if _, err := frameAt(spec, index); err != nil {
		return err
	}
	if pop == "shout" {
		if err := ensureShoutBar(spec, index); err != nil {
			return err
		}
		if spec.Layers[index].Type != "frame" {
			index++
		}
	}
	if _, err := frameAt(spec, index); err != nil {
		return err
	}
	spec.Layers[index].Pop = pop
	return poster.ValidateSpec(*spec)
}

// CutBackground stores mask face or subject on one frame layer.
// A configured segmenter captures and stores the subject matte during the edit.
func (s *Service) CutBackground(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, mask string) (Thumbnail, error) {
	mask = strings.ToLower(strings.TrimSpace(mask))
	if mask != "face" && mask != "subject" {
		return Thumbnail{}, errors.New("mask must be face or subject")
	}
	if mask == "subject" {
		if s != nil && s.capturer != nil && s.library != nil {
			return s.CaptureSubjectMask(ctx, a, id, rev, index)
		}
		if err := s.refuseUnavailableSubjectCutout(ctx, a, id, index); err != nil {
			return Thumbnail{}, err
		}
	}
	if mask == "face" {
		if hold := s.missingFaceHold(ctx, a, id, index); hold != nil {
			return Thumbnail{}, hold
		}
	}
	return s.withPosterSpec(ctx, a, id, rev, "cut_background", "Cut thumbnail background", func(spec *poster.Spec) error {
		return CutFrameBackground(spec, index, mask)
	})
}

type subjectMaskSource interface {
	SubjectMask(context.Context, string, float64) (image.Image, error)
}

// refuseUnavailableSubjectCutout checks the renderer before Mutate.
// A renderer with no subject-mask method fails with no database read.
// A renderer that errors leaves the saved draft unchanged.
func (s *Service) refuseUnavailableSubjectCutout(ctx context.Context, a Actor, id pgtype.UUID, index int) error {
	const unchanged = "subject cutout is unavailable: no stored subject mask; the draft was not changed"
	if s == nil || s.renderer == nil {
		return errors.New(unchanged)
	}
	provider, ok := s.renderer.(subjectMaskSource)
	if !ok {
		return errors.New(unchanged)
	}
	thumb, err := s.loadAuthorized(ctx, a, id)
	if err != nil {
		return err
	}
	spec, err := poster.ParseSpec(thumb.Spec)
	if err != nil {
		return err
	}
	layer, err := frameAt(&spec, index)
	if err != nil {
		return err
	}
	if _, err = provider.SubjectMask(ctx, layer.Video, layer.T); err != nil {
		return fmt.Errorf("subject cutout is unavailable: %w; the draft was not changed", err)
	}
	return nil
}

// SetBobblehead stores a bobble head scale and optional body scale and face index.
// A nil face index clears any stored face so the largest face is used.
func (s *Service) SetBobblehead(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, head float64, body *float64, face *int) (Thumbnail, error) {
	return s.withPosterSpec(ctx, a, id, rev, "set_bobblehead", "Set thumbnail bobblehead", func(spec *poster.Spec) error {
		return SetFrameBobblehead(spec, index, head, body, face, true)
	})
}

// SetPop stores a sticker, shout, float, or pile treatment on one frame layer.
func (s *Service) SetPop(ctx context.Context, a Actor, id pgtype.UUID, rev *int, index int, pop string) (Thumbnail, error) {
	return s.withPosterSpec(ctx, a, id, rev, "set_pop", "Set thumbnail pop", func(spec *poster.Spec) error {
		return SetFramePop(spec, index, pop)
	})
}

func (s *Service) withPosterSpec(ctx context.Context, a Actor, id pgtype.UUID, rev *int, action, summary string, edit func(*poster.Spec) error) (Thumbnail, error) {
	return s.Mutate(ctx, a, id, rev, action, summary, func(raw map[string]any) error {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		spec, err := poster.ParseSpec(encoded)
		if err != nil {
			return err
		}
		if err = edit(&spec); err != nil {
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
}

func applyBobblePatch(spec *poster.Spec, index int, patch LayerPatch) error {
	if patch.Mask != nil {
		if err := CutFrameBackground(spec, index, *patch.Mask); err != nil {
			return err
		}
	}
	if patch.HeadScale == nil && patch.BodyScale == nil && patch.FaceIndex == nil {
		return nil
	}
	if index < 0 || index >= len(spec.Layers) {
		return errors.New("layer index out of range")
	}
	head := spec.Layers[index].HeadScale
	if patch.HeadScale != nil {
		head = *patch.HeadScale
	}
	return SetFrameBobblehead(spec, index, head, patch.BodyScale, patch.FaceIndex, patch.FaceIndex != nil)
}

func frameAt(spec *poster.Spec, index int) (*poster.Layer, error) {
	if spec == nil || index < 0 || index >= len(spec.Layers) {
		return nil, errors.New("layer index out of range")
	}
	if spec.Layers[index].Type != "frame" {
		return nil, errors.New("layer is not a frame")
	}
	return &spec.Layers[index], nil
}

func frameCount(spec poster.Spec) int {
	n := 0
	for _, layer := range spec.Layers {
		if layer.Type == "frame" {
			n++
		}
	}
	return n
}

func pileFrames(spec *poster.Spec, index int) error {
	if _, err := frameAt(spec, index); err != nil {
		return err
	}
	if frameCount(*spec)+2 > 3 {
		return errors.New("pile would add a fourth frame layer; a thumbnail can contain at most three frame layers")
	}
	if len(spec.Layers)+2 > 100 {
		return errors.New("at most 100 total layers are allowed")
	}
	base := cloneLayer(spec.Layers[index])
	base.Pop = ""
	scales := []float64{1, 1.45, 1.9}
	layers := make([]poster.Layer, 0, len(spec.Layers)+2)
	for i, layer := range spec.Layers {
		if i != index {
			layers = append(layers, layer)
			continue
		}
		for _, scale := range scales {
			copyLayer := cloneLayer(base)
			copyLayer.HeadScale = scale
			layers = append(layers, copyLayer)
		}
	}
	spec.Layers = layers
	return poster.ValidateSpec(*spec)
}

func ensureShoutBar(spec *poster.Spec, index int) error {
	if index > 0 && spec.Layers[index-1].Type == "bar" {
		spec.Layers[index-1].Color = "accent"
		return nil
	}
	if len(spec.Layers)+1 > 100 {
		return errors.New("at most 100 total layers are allowed")
	}
	frame := spec.Layers[index]
	bar := poster.Layer{Type: "bar", Color: "accent"}
	switch {
	case len(frame.Box) == 4:
		bar.Box = append([]float64(nil), frame.Box...)
	case frame.Place != nil:
		place := *frame.Place
		bar.Place = &place
	case len(spec.Size) == 2 && spec.Size[0] > 0 && spec.Size[1] > 0:
		bar.Box = []float64{0, 0, float64(spec.Size[0]), float64(spec.Size[1])}
	default:
		return errors.New("shout bar requires a frame box")
	}
	spec.Layers = append(spec.Layers, poster.Layer{})
	copy(spec.Layers[index+1:], spec.Layers[index:])
	spec.Layers[index] = bar
	return nil
}

func cloneLayer(layer poster.Layer) poster.Layer {
	layer.Box = append([]float64(nil), layer.Box...)
	layer.Crop = append([]float64(nil), layer.Crop...)
	layer.Focus = append([]float64(nil), layer.Focus...)
	layer.XY = append([]float64(nil), layer.XY...)
	if layer.Place != nil {
		place := *layer.Place
		layer.Place = &place
	}
	if layer.FaceIndex != nil {
		face := *layer.FaceIndex
		layer.FaceIndex = &face
	}
	if layer.Shadow != nil {
		shadow := *layer.Shadow
		layer.Shadow = &shadow
	}
	if layer.Words != nil {
		layer.Words = append([]poster.Word(nil), layer.Words...)
	}
	return layer
}

func validBobbleHead(v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return false
	}
	if v == 0 || math.Abs(v-1) <= 1e-9 {
		return true
	}
	return v >= 1.15-1e-6 && v <= 2.4+1e-6
}

func validBobbleBody(v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return false
	}
	if v == 0 {
		return true
	}
	return v >= 0.6-1e-6 && v <= 1+1e-6
}

func (p LayerPatch) hasFrameEffect() bool {
	return p.Mask != nil || p.HeadScale != nil || p.BodyScale != nil || p.Pop != nil || p.FaceIndex != nil
}

// hasLayerChrome is a visibility, lock, or group edit. Those are not geometry.
func (p LayerPatch) hasLayerChrome() bool {
	return p.Visible != nil || p.Locked != nil || p.Group != nil || p.Opacity != nil || p.Rotate != nil
}

// touchesGeometry is a move, mask, crop, or reorder. A locked layer rejects it.
// Opacity and rotation change the painted pixels around the subject.
func (p LayerPatch) touchesGeometry() bool {
	return len(p.Box) != 0 || len(p.XY) != 0 || len(p.Crop) != 0 || p.Words != nil || p.Size != nil || p.MaxW != nil || p.Time != nil || p.Video != "" || p.ColorKey != "" || p.Place != nil || p.ClearPlacement || p.ResetCrop || p.hasFrameEffect() || p.Action == "delete" || p.Action == "reorder" || p.Opacity != nil || p.Rotate != nil
}

// rejectLockedLayer refuses a geometry edit while the layer is locked.
// Unlocking and moving in the same request is also refused.
func rejectLockedLayer(locked bool, patch LayerPatch) error {
	if !patch.touchesGeometry() {
		return nil
	}
	if locked || (patch.Locked != nil && !*patch.Locked) {
		return errors.New("layer is locked")
	}
	return nil
}
