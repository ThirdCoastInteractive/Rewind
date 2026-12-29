package poster

import (
	"fmt"
	"math"
	"strings"
)

// Box is an output-space rectangle in x,y,width,height order.
type Box struct{ X, Y, W, H float64 }

// Placement describes a semantic anchor used by a canvas or MCP editor.
type Placement struct {
	Anchor string  `json:"anchor"`
	Of     string  `json:"of,omitempty"`
	Fit    string  `json:"fit,omitempty"`
	Align  string  `json:"align,omitempty"`
	Inset  float64 `json:"inset,omitempty"`
	Scale  float64 `json:"scale,omitempty"`
}

// Geometry supplies the layout and face boxes needed to resolve a placement.
type Geometry struct {
	Width, Height                                                  float64
	LeftPanel, RightPanel, TopPanel, BottomPanel, FaceBox, HostBox Box
	Layers                                                         []Box
	FaceBoxes                                                      map[int]Box
	SafeZone                                                       Box
}

// GeometryForLayout returns the semantic panels used by built-in thumbnail layouts.
func GeometryForLayout(layout string, width, height float64) Geometry {
	g := Geometry{Width: width, Height: height, SafeZone: Box{0, 154, 950, 1286}}
	switch layout {
	case "subject_big":
		subjectW := width * 1140 / 1920
		g.LeftPanel = Box{0, 0, subjectW, height}
		g.RightPanel = Box{subjectW, 0, width - subjectW, height}
		g.HostBox = Box{subjectW + width*42/1920, height * 558 / 1080, (width - subjectW) - width*84/1920, height * 480 / 1080}
	case "stack916":
		g.LeftPanel = Box{0, 0, width, height * 1440 / 1920}
		g.RightPanel = Box{0, height * 1440 / 1920, width, height * 480 / 1920}
		g.TopPanel = g.LeftPanel
		g.BottomPanel = g.RightPanel
		g.HostBox = Box{40, 1080, 870, 350}
		g.SafeZone = Box{0, 154, 950, 1286}
	default:
		g.LeftPanel = Box{0, 0, width / 2, height}
		g.RightPanel = Box{width / 2, 0, width / 2, height}
		g.TopPanel = Box{0, 0, width, height / 2}
		g.BottomPanel = Box{0, height / 2, width, height / 2}
		g.HostBox = g.RightPanel
	}
	if g.TopPanel.W == 0 {
		g.TopPanel = Box{0, 0, width, height / 2}
	}
	if g.BottomPanel.W == 0 {
		g.BottomPanel = Box{0, height / 2, width, height / 2}
	}
	return g
}

// ResolveSpecPlacements persists resolved output geometry alongside anchors.
func ResolveSpecPlacements(s *Spec) error {
	if s == nil {
		return fmt.Errorf("spec is required")
	}
	w, h, err := specDimensions(*s)
	if err != nil {
		return err
	}
	g := GeometryForLayout(s.Layout, float64(w), float64(h))
	if s.Geometry != nil {
		g = *s.Geometry
	}
	g.Layers = make([]Box, len(s.Layers))
	for i, l := range s.Layers {
		if len(l.Box) == 4 {
			g.Layers[i] = Box{l.Box[0], l.Box[1], l.Box[2], l.Box[3]}
		}
	}
	for i := range s.Layers {
		l := &s.Layers[i]
		if l.Place == nil || (l.Type == "text" && len(l.XY) == 2) || (l.Type != "text" && len(l.Box) == 4) {
			continue
		}
		size := Box{}
		if len(l.Box) == 4 {
			size = Box{l.Box[0], l.Box[1], l.Box[2], l.Box[3]}
		}
		if size.W <= 0 || size.H <= 0 {
			size = Box{}
		}
		box, e := ResolveAnchor(*l.Place, size, g)
		if e != nil {
			return fmt.Errorf("layer %d: %w", i, e)
		}
		l.Box = []float64{box.X, box.Y, box.W, box.H}
		g.Layers[i] = box
		if l.Type == "text" {
			l.XY = []float64{box.X + box.W/2, box.Y}
			l.Anchor = "center"
		}
	}
	return nil
}

// ResolveAnchor positions a requested layer box inside a semantic layout box.
func ResolveAnchor(p Placement, size Box, g Geometry) (Box, error) {
	target := Box{}
	switch p.Anchor {
	case "left_panel":
		target = g.LeftPanel
	case "right_panel":
		target = g.RightPanel
	case "top_panel":
		target = g.TopPanel
	case "bottom_panel":
		target = g.BottomPanel
	case "fill":
		target = Box{0, 0, g.Width, g.Height}
	case "center":
		target = Box{0, 0, g.Width, g.Height}
	case "face_box":
		target = g.FaceBox
	case "host_box":
		target = g.HostBox
	case "safe_zone":
		target = g.SafeZone
		if target.W == 0 {
			target = Box{0, 154, 950, 1286}
		}
	default:
		if strings.HasPrefix(p.Anchor, "layer:") {
			var i int
			if _, err := fmt.Sscanf(strings.TrimPrefix(p.Anchor, "layer:"), "%d", &i); err != nil || i < 0 || i >= len(g.Layers) {
				return Box{}, fmt.Errorf("unknown layer anchor %q", p.Anchor)
			}
			target = g.Layers[i]
		} else {
			return Box{}, fmt.Errorf("unknown anchor %q", p.Anchor)
		}
	}
	if p.Anchor == "face_box" && strings.HasPrefix(p.Of, "layer:") {
		var i int
		if _, err := fmt.Sscanf(strings.TrimPrefix(p.Of, "layer:"), "%d", &i); err != nil {
			return Box{}, fmt.Errorf("invalid face source %q", p.Of)
		}
		if b, ok := g.FaceBoxes[i]; ok {
			target = b
		}
	}
	if target.W <= 0 || target.H <= 0 {
		return Box{}, fmt.Errorf("anchor %q has no geometry", p.Anchor)
	}
	if p.Align != "" && p.Align != "center" && p.Align != "top" && p.Align != "bottom" && p.Align != "left" && p.Align != "right" {
		return Box{}, fmt.Errorf("invalid placement alignment %q", p.Align)
	}
	if p.Fit != "" && p.Fit != "cover" && p.Fit != "contain" {
		return Box{}, fmt.Errorf("invalid placement fit %q", p.Fit)
	}
	if p.Inset != 0 {
		target.X += p.Inset
		target.Y += p.Inset
		target.W -= 2 * p.Inset
		target.H -= 2 * p.Inset
	}
	if target.W <= 0 || target.H <= 0 {
		return Box{}, fmt.Errorf("inset collapses anchor %q", p.Anchor)
	}
	if p.Scale != 0 && (p.Scale < .1 || p.Scale > 1) {
		return Box{}, fmt.Errorf("placement scale must be between 0.1 and 1")
	}
	if p.Scale == 0 && p.Fit == "" && p.Inset == 0 && p.Anchor != "center" {
		return target, nil
	}
	scale := p.Scale
	if scale <= 0 {
		scale = 1
	}
	if scale > 1 {
		scale = 1
	}
	if size.W <= 0 || size.H <= 0 {
		size.W, size.H = target.W, target.H
	}
	w, h := size.W*scale, size.H*scale
	if p.Fit == "cover" {
		k := math.Max(target.W/w, target.H/h)
		w *= k
		h *= k
	} else if p.Fit == "contain" {
		k := math.Min(target.W/w, target.H/h)
		w *= k
		h *= k
	}
	align := p.Align
	if align == "" {
		align = "center"
	}
	x, y := target.X+(target.W-w)/2, target.Y+(target.H-h)/2
	switch align {
	case "top":
		y = target.Y
	case "bottom":
		y = target.Y + target.H - h
	case "left":
		x = target.X
	case "right":
		x = target.X + target.W - w
	}
	return Box{x, y, w, h}, nil
}
