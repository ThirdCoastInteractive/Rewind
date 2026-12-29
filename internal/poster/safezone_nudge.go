package poster

import (
	"fmt"
	"image"
	"math"
	"strings"
)

// Shorts safe rectangle used by CheckSafeZone. Face centers may sit on the
// boundary. The right and vertical limits are the ones that check rejects.
const (
	shortSafeRight  = 950.0
	shortSafeTop    = 154.0
	shortSafeBottom = 1440.0
)

// NudgeShortSpec moves Shorts text, bordered panels, and photo frames so the
// layout passes CheckSafeZone. Photo frames shift by the smallest translation
// that puts every mapped face center inside the safe rectangle. A frame whose
// faces cannot all fit is left where it is. The returned spec is a copy.
func NudgeShortSpec(s Spec, layerFaces [][]Face, layerImages []image.Image) (Spec, error) {
	if len(s.Size) != 2 || s.Size[0] != 1080 || s.Size[1] != 1920 {
		return s, fmt.Errorf("safe-zone nudge applies only to 1080x1920 specs")
	}
	out := cloneSpec(s)
	nudgeFrameBoxes(&out, layerFaces, layerImages)
	faces := mappedFaces(out, layerFaces, layerImages)
	pushTextOffFaces(&out, faces)
	repaired, err := RepairSafeZone(out, faces)
	if err != nil {
		faces = mappedFaces(out, layerFaces, layerImages)
		if zone := CheckSafeZone(out, faces); zone.OK {
			return out, nil
		}
		detail := err.Error()
		if zone := CheckSafeZone(out, faces); len(zone.Problems) > 0 {
			detail = strings.Join(zone.Problems, "; ")
		}
		return Spec{}, fmt.Errorf("safe-zone nudge could not fix: %s", detail)
	}
	faces = mappedFaces(repaired, layerFaces, layerImages)
	if zone := CheckSafeZone(repaired, faces); !zone.OK {
		return Spec{}, fmt.Errorf("safe-zone nudge could not fix: %s", strings.Join(zone.Problems, "; "))
	}
	return repaired, nil
}

func cloneSpec(s Spec) Spec {
	s.Layers = append([]Layer(nil), s.Layers...)
	for i := range s.Layers {
		s.Layers[i].Box = append([]float64(nil), s.Layers[i].Box...)
		s.Layers[i].XY = append([]float64(nil), s.Layers[i].XY...)
	}
	return s
}

func nudgeFrameBoxes(s *Spec, layerFaces [][]Face, layerImages []image.Image) {
	for i := range s.Layers {
		layer := &s.Layers[i]
		if layer.Type != "frame" || layer.Border != "" || len(layer.Box) != 4 {
			continue
		}
		if i >= len(layerFaces) || i >= len(layerImages) || layerImages[i] == nil {
			continue
		}
		// mapFaceToOutput places the face from the rounded box, so a float
		// shift can leave the center on the slack edge. A second pass moves
		// that rounded origin the rest of the way.
		for pass := 0; pass < 3; pass++ {
			faces := make([]Face, 0, len(layerFaces[i]))
			for _, face := range layerFaces[i] {
				mapped, ok := mapFaceToOutput(*layer, face, layerImages[i])
				if ok {
					faces = append(faces, mapped)
				}
			}
			dx, dy, ok := faceTranslation(s, faces)
			if !ok || (dx == 0 && dy == 0) {
				break
			}
			layer.Box[0] += dx
			layer.Box[1] += dy
		}
	}
}

// faceTranslation is the shift that places every face center inside the safe
// rectangle. ok is false when the faces span more than that rectangle.
func faceTranslation(s *Spec, faces []Face) (dx, dy float64, ok bool) {
	minY, maxY := math.Inf(1), math.Inf(-1)
	maxX := math.Inf(-1)
	count := 0
	for _, face := range faces {
		if face.W < 50 {
			continue
		}
		cx, cy := face.X+face.W/2, face.Y+face.H/2
		if faceCenterInsideBorder(s, cx, cy) {
			continue
		}
		count++
		minY = math.Min(minY, cy)
		maxY = math.Max(maxY, cy)
		maxX = math.Max(maxX, cx)
	}
	if count == 0 {
		return 0, 0, true
	}
	// Half a pixel inside the rejected edge so float rounding still passes.
	const slack = 0.5
	if maxX > shortSafeRight-slack {
		dx = shortSafeRight - slack - maxX
	}
	if minY < shortSafeTop+slack {
		dy = shortSafeTop + slack - minY
	}
	if maxY+dy > shortSafeBottom-slack {
		dy = shortSafeBottom - slack - maxY
	}
	if minY+dy < shortSafeTop-0.01 {
		return 0, 0, false
	}
	return dx, dy, true
}

func faceCenterInsideBorder(s *Spec, cx, cy float64) bool {
	if s == nil {
		return false
	}
	for _, layer := range s.Layers {
		if layer.Type != "frame" || layer.Border == "" || len(layer.Box) != 4 {
			continue
		}
		r := rect(layer.Box)
		if cx >= float64(r.Min.X) && cx <= float64(r.Max.X) && cy >= float64(r.Min.Y) && cy <= float64(r.Max.Y) {
			return true
		}
	}
	return false
}

func mappedFaces(s Spec, layerFaces [][]Face, layerImages []image.Image) []Face {
	var out []Face
	for i, layer := range s.Layers {
		if layer.Type != "frame" || i >= len(layerFaces) || i >= len(layerImages) || layerImages[i] == nil {
			continue
		}
		for _, face := range layerFaces[i] {
			mapped, ok := mapFaceToOutput(layer, face, layerImages[i])
			if ok {
				out = append(out, mapped)
			}
		}
	}
	return out
}

func pushTextOffFaces(s *Spec, faces []Face) {
	for pass := 0; pass < 4; pass++ {
		moved := false
		for i := range s.Layers {
			layer := &s.Layers[i]
			if layer.Type != "text" || len(layer.XY) != 2 {
				continue
			}
			text := textOutputRect(*s, *layer)
			if text.Empty() {
				continue
			}
			for _, face := range faces {
				if face.W < 50 {
					continue
				}
				cx, cy := face.X+face.W/2, face.Y+face.H/2
				if faceCenterInsideBorder(s, cx, cy) {
					continue
				}
				fr := image.Rect(int(math.Floor(face.X)), int(math.Floor(face.Y)), int(math.Ceil(face.X+face.W)), int(math.Ceil(face.Y+face.H)))
				hit := fr.Intersect(text)
				if hit.Empty() {
					continue
				}
				if hit.Dy() <= hit.Dx() {
					if cy >= float64(text.Min.Y+text.Max.Y)/2 {
						layer.XY[1] -= float64(hit.Dy())
					} else {
						layer.XY[1] += float64(hit.Dy())
					}
				} else if cx >= float64(text.Min.X+text.Max.X)/2 {
					layer.XY[0] -= float64(hit.Dx())
				} else {
					layer.XY[0] += float64(hit.Dx())
				}
				text = textOutputRect(*s, *layer)
				moved = true
			}
		}
		if !moved {
			return
		}
	}
}
