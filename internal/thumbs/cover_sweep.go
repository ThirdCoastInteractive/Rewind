package thumbs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
)

// CoverHold is a cover decision that does not write a new revision.
type CoverHold struct {
	State         string
	AllowedAction string
	Check         string
	Message       string
}

func (e *CoverHold) Error() string {
	if e == nil {
		return "cover hold"
	}
	if e.Message != "" {
		return e.Message
	}
	return e.State
}

var officialCoverColors = map[string]bool{
	"#FFFFFF": true,
	"#FFD400": true,
	"#E8B923": true,
	"#F5C518": true,
	"#C6FF00": true,
}

// rejectCoverSpec reports a deterministic cover defect.
// A person is not rejected here. Official white and yellow theme colors stay valid.
func rejectCoverSpec(raw []byte, agent bool) *CoverHold {
	var spec struct {
		Size   []float64    `json:"size"`
		Video  string       `json:"video"`
		Layout string       `json:"layout"`
		Layers []coverLayer `json:"layers"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil || len(spec.Layers) == 0 {
		return nil
	}
	width, height := 1280.0, 720.0
	if len(spec.Size) == 2 && spec.Size[0] > 0 && spec.Size[1] > 0 {
		width, height = spec.Size[0], spec.Size[1]
	}
	framing := poster.Spec{Layout: spec.Layout, Size: []int{int(width), int(height)}, Layers: make([]poster.Layer, len(spec.Layers))}
	for i, layer := range spec.Layers {
		framing.Layers[i] = layer.Layer
	}
	// Resolve semantic panel bounds just as the renderer does. Invalid
	// placements are diagnosed by the renderer's normal validation.
	placementsOK := poster.ResolveSpecPlacements(&framing) == nil
	type frameView struct {
		video, timestamp, mask string
		bounds                 image.Rectangle
		followsFace            bool
		faceIndex              int
	}
	seen := map[frameView]bool{}
	for i, layer := range spec.Layers {
		kind := strings.ToLower(strings.TrimSpace(layer.Type))
		if kind == "frame" || kind == "panel" || (kind == "" && layer.Video != "") {
			if layer.Visible != nil && !*layer.Visible {
				continue
			}
			video := strings.TrimSpace(layer.Video)
			if video == "" {
				video = strings.TrimSpace(spec.Video)
			}
			if video == "" {
				return coverRejected("empty_panel", "A panel has no source frame. Change the cover.")
			}
			frame := layer.Layer
			if placementsOK {
				frame = framing.Layers[i]
			}
			bounds, followsFace := poster.FramedSourceBounds(frame)
			key := frameView{video: video, timestamp: trimFloat(layer.T), bounds: bounds, followsFace: followsFace, mask: layer.Mask, faceIndex: -1}
			if layer.Mask == "face" && layer.FaceIndex != nil {
				key.faceIndex = *layer.FaceIndex
			}
			if seen[key] {
				return coverRejected("duplicate_frame", "Two panels show the same part of the same source frame. Choose a different crop, subject, or frame.")
			}
			seen[key] = true
		}
		if kind == "text" || len(layer.Words) > 0 {
			if outside(layer, width, height) {
				return coverRejected("text_outside", "Text sits outside the frame. Change the cover.")
			}
			hook := hookText(layer.Words)
			words := wordCount(hook)
			if words > 8 || len([]rune(hook)) > 42 {
				return coverRejected("hook_too_long", "The hook is longer than 8 words or 42 characters. Change the cover.")
			}
			if agent && layer.Color != "" && !officialColor(layer.Color) {
				return coverRejected("text_color", "Text color is not a show theme color. Change the cover.")
			}
		}
	}
	return nil
}

func coverRejected(check, message string) *CoverHold {
	return &CoverHold{State: "cover_rejected", AllowedAction: "change_cover", Check: check, Message: message}
}

func officialColor(value string) bool {
	text := strings.ToUpper(strings.TrimSpace(value))
	if !strings.HasPrefix(text, "#") {
		return true
	}
	return officialCoverColors[text]
}

func outside(layer coverLayer, width, height float64) bool {
	if len(layer.Box) >= 4 {
		x, y, w, h := layer.Box[0], layer.Box[1], layer.Box[2], layer.Box[3]
		if x < -1 || y < -1 || x+w > width+1 || y+h > height+1 {
			return true
		}
	}
	if len(layer.XY) >= 2 {
		if layer.XY[0] < -1 || layer.XY[1] < -1 || layer.XY[0] > width+1 || layer.XY[1] > height+1 {
			return true
		}
	}
	return false
}

func hookText(words []json.RawMessage) string {
	parts := make([]string, 0, len(words))
	for _, raw := range words {
		text := wordText(raw)
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func wordText(raw json.RawMessage) string {
	var pair []*string
	if json.Unmarshal(raw, &pair) == nil && len(pair) > 0 && pair[0] != nil {
		return strings.TrimSpace(*pair[0])
	}
	var object struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &object) == nil {
		return strings.TrimSpace(object.Text)
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	return ""
}

func wordCount(text string) int {
	n := 0
	in := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			in = false
			continue
		}
		if !in {
			n++
			in = true
		}
	}
	return n
}

func trimFloat(v float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", v), "0"), ".")
}

func markThumbBot(ctx context.Context, tx pgx.Tx, kind string) error {
	if kind != "bot" && kind != "agent" {
		return nil
	}
	return db.New(tx).SetThumbnailBotActor(ctx)
}

func (s *Service) coverAlreadyExamined(ctx context.Context, project pgtype.UUID, coverRev int, raw []byte) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	q := s.db.Queries(ctx)
	revision, err := q.GetCoverSweepProjectRevision(ctx, project)
	if err != nil {
		return false, err
	}
	return q.HasCoverSweep(ctx, &db.HasCoverSweepParams{
		ProjectID: project, ProjectRevision: revision, CoverRevision: int32(coverRev), InputVersion: coverInputVersion(raw),
	})
}

func recordCoverSweep(ctx context.Context, tx pgx.Tx, project pgtype.UUID, coverRev int, raw []byte, thumbnail pgtype.UUID) error {
	return db.New(tx).RecordCoverSweep(ctx, &db.RecordCoverSweepParams{
		ProjectID: project, CoverRevision: int32(coverRev), InputVersion: coverInputVersion(raw), ThumbnailID: thumbnail,
	})
}

// missingFaceHold stops a bot from rendering the same cutout when no face observation is stored.
// The saved cover stays as it is. A later observation, frame, or effect is checked again.
func (s *Service) missingFaceHold(ctx context.Context, a Actor, id pgtype.UUID, index int) *CoverHold {
	if a.Kind != "bot" && a.Kind != "agent" {
		return nil
	}
	thumb, err := s.loadAuthorized(ctx, a, id)
	if err != nil {
		return nil
	}
	spec, err := poster.ParseSpec(thumb.Spec)
	if err != nil {
		return nil
	}
	layer, err := frameAt(&spec, index)
	if err != nil {
		return nil
	}
	var renderer PosterRenderer
	switch configured := s.renderer.(type) {
	case PosterRenderer:
		renderer = configured
	case *PosterRenderer:
		if configured != nil {
			renderer = *configured
		}
	}
	provider := renderer.faceProvider()
	var faces []poster.Face
	if provider != nil {
		faces, err = provider.Faces(ctx, layer.Video, layer.T)
	}
	if provider == nil || err != nil || len(faces) == 0 {
		return &CoverHold{
			State:         "missing_face_observation",
			AllowedAction: "stop",
			Check:         "missing_face_observation",
			Message:       "No stored face observation for this frame. Stop. The cover is unchanged.",
		}
	}
	return nil
}

func coverInputVersion(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type coverLayer struct {
	poster.Layer
	Words []json.RawMessage `json:"words"`
}
