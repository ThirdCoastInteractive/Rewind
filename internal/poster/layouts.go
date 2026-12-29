package poster

import (
	"fmt"
	"strings"
)

// BuiltinLayout seeds one of the approved thumbnail layouts. textLines are
// optional and contain up to two lines of [word,colour-key] pairs.
func BuiltinLayout(layout string, size []int, style, video string, subjectT, hostT float64, textLines [][]Word) (Spec, error) {
	s := Spec{Layout: layout, Style: style, Size: append([]int(nil), size...), Quality: 90, Video: strings.TrimSpace(video), Layers: []Layer{}}
	baseFontSize := 380.0
	s.Override.Size = &baseFontSize
	w, h, e := specDimensions(s)
	if e != nil {
		return Spec{}, e
	}
	sx, sy := float64(w)/1920, float64(h)/1080
	addFrame := func(t float64, box []float64, role, border string, bw float64) {
		s.Layers = append(s.Layers, Layer{Type: "frame", T: t, Video: s.Video, Box: box, Focus: []float64{.5, .4}, Fit: "cover", Role: role, Border: border, BorderW: bw})
	}
	addLine := func(line int, x, y, sz, maxw float64, anchor string) {
		if line >= len(textLines) || len(textLines[line]) == 0 {
			return
		}
		s.Layers = append(s.Layers, Layer{Type: "text", Words: textLines[line], XY: []float64{x, y}, Size: sz, MaxW: maxw, Anchor: anchor})
	}
	switch layout {
	case "split":
		if w == 1080 {
			return Spec{}, fmt.Errorf("split layout is for yt or long thumbnails")
		}
		half := float64(w) / 2
		addFrame(subjectT, []float64{0, 0, half, float64(h)}, "subject", "", 0)
		addFrame(hostT, []float64{half, 0, half, float64(h)}, "host", "", 0)
		s.Layers = append(s.Layers, Layer{Type: "bar", Box: []float64{half - 6*float64(w)/1280, 0, 12 * float64(w) / 1280, float64(h)}, Color: "accent"})
		addLine(0, half, 28*sy, 140*sy, half-80, "center")
		addLine(1, half, 162*sy, 140*sy, half-80, "center")
	case "subject_big":
		if w == 1080 {
			return Spec{}, fmt.Errorf("subject_big layout is for yt or long thumbnails")
		}
		subjectW := 1140 * sx
		rightW := float64(w) - subjectW
		addFrame(subjectT, []float64{0, 0, subjectW, float64(h)}, "subject", "", 0)
		s.Layers = append(s.Layers, Layer{Type: "bar", Box: []float64{subjectW, 0, rightW, float64(h)}, Color: "#16130A"})
		hostBox := []float64{subjectW + 42*sx, 558 * sy, rightW - 84*sx, 480 * sy}
		addFrame(hostT, hostBox, "host", "accent", 12*sx)
		cx := subjectW + rightW/2
		addLine(0, cx, 21*sy, 275*sy, rightW-30*sx, "center")
		addLine(1, cx, 296*sy, 220*sy, rightW-30*sx, "center")
	case "stack916":
		if w != 1080 {
			return Spec{}, fmt.Errorf("stack916 layout requires 1080x1920")
		}
		addFrame(subjectT, []float64{0, 0, 1080, 1440}, "subject", "", 0)
		addFrame(hostT, []float64{0, 1440, 1080, 480}, "filler", "", 0)
		addFrame(hostT, []float64{40, 1080, 870, 350}, "host", "accent", 10)
		// Four crisp 12px accent bars frame the canvas edges.
		s.Layers = append(s.Layers,
			Layer{Type: "bar", Box: []float64{0, 0, 1080, 12}, Color: "accent"},
			Layer{Type: "bar", Box: []float64{0, 1908, 1080, 12}, Color: "accent"},
			Layer{Type: "bar", Box: []float64{0, 0, 12, 1920}, Color: "accent"},
			Layer{Type: "bar", Box: []float64{1068, 0, 12, 1920}, Color: "accent"},
		)
		cx := 485.0
		scale := 300.0 / 380.0
		addLine(0, cx, 700, 200*scale, 860, "center")
		addLine(1, cx, 880, 180*scale, 860, "center")
		s.Override = Style{Size: &baseFontSize, OutlineStack: []OutlineStroke{{Color: "#000000", Width: 20}}, Rotation: ptrFloat(0), DisableGradient: true}
	default:
		return Spec{}, fmt.Errorf("unknown thumbnail layout %q", layout)
	}
	if err := ValidateSpec(s); err != nil {
		return Spec{}, err
	}
	return s, nil
}
