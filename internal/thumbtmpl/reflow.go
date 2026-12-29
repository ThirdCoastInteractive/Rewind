package thumbtmpl

import "fmt"

// VariantFor returns the composition for aspect.
// A missing variant uses Reflow. scale copies the nearest variant.
// stack moves a side-by-side subject pair into a vertical stack when the
// target is taller than the source, and the reverse when the target is wider.
func (t Template) VariantFor(aspect string) (Variant, error) {
	if !knownAspect(aspect) {
		return Variant{}, fmt.Errorf("unknown aspect %q", aspect)
	}
	if v, ok := t.Variants[aspect]; ok {
		return v, nil
	}
	policy := t.Reflow
	if policy == "" {
		policy = ReflowScale
	}
	sourceAspect, source, ok := nearestVariant(t, aspect)
	if !ok {
		return Variant{}, fmt.Errorf("template %s has no variants", t.Key)
	}
	switch policy {
	case ReflowReject:
		return Variant{}, fmt.Errorf("template %s has no %s variant", t.Key, aspect)
	case ReflowScale:
		return source, nil
	case ReflowStack:
		return stackReflow(source, sourceAspect, aspect), nil
	default:
		return Variant{}, fmt.Errorf("reflow %q is unknown", policy)
	}
}

func nearestVariant(t Template, want string) (string, Variant, bool) {
	order := []string{Aspect16x9, Aspect9x16, Aspect1x1, Aspect4x5}
	// Prefer the opposite orientation first so stack has something to do.
	if want == Aspect9x16 || want == Aspect4x5 {
		order = []string{Aspect16x9, Aspect1x1, Aspect4x5, Aspect9x16}
	}
	if want == Aspect16x9 {
		order = []string{Aspect9x16, Aspect4x5, Aspect1x1, Aspect16x9}
	}
	for _, aspect := range order {
		if v, ok := t.Variants[aspect]; ok {
			return aspect, cloneVariant(v), true
		}
	}
	for aspect, v := range t.Variants {
		return aspect, cloneVariant(v), true
	}
	return "", Variant{}, false
}

func stackReflow(v Variant, from, to string) Variant {
	out := cloneVariant(v)
	idx := subjectIndexes(out.Layers)
	if len(idx) < 2 {
		return out
	}
	a := &out.Layers[idx[0]]
	b := &out.Layers[idx[1]]
	dx := abs(a.X - b.X)
	dy := abs(a.Y - b.Y)
	taller := aspectTall(to) && !aspectTall(from)
	wider := !aspectTall(to) && aspectTall(from)
	if taller && dx > dy {
		placeStacked(a, b)
		dropBottomText(out.Layers)
		return out
	}
	if wider && dy > dx {
		placeSideBySide(a, b)
		return out
	}
	return out
}

func placeStacked(a, b *Layer) {
	if a.Y > b.Y {
		a, b = b, a
	}
	a.Anchor, b.Anchor = AnchorCenter, AnchorCenter
	a.X, b.X = 0.5, 0.5
	a.Y, b.Y = 0.28, 0.72
	a.W, b.W = capFrac(a.W, 0.92), capFrac(b.W, 0.92)
	a.H, b.H = capFrac(a.H, 0.40), capFrac(b.H, 0.40)
}

func placeSideBySide(a, b *Layer) {
	if a.X > b.X {
		a, b = b, a
	}
	a.Anchor, b.Anchor = AnchorCenter, AnchorCenter
	a.X, b.X = 0.27, 0.73
	a.Y, b.Y = 0.46, 0.46
	a.W, b.W = capFrac(a.W, 0.42), capFrac(b.W, 0.42)
	a.H, b.H = capFrac(a.H, 0.78), capFrac(b.H, 0.78)
}

func dropBottomText(layers []Layer) {
	for i := range layers {
		if layers[i].Type != LayerText {
			continue
		}
		if layers[i].Y > 0.62 {
			layers[i].Y = 0.92
			layers[i].Anchor = AnchorBottom
		}
	}
}

func subjectIndexes(layers []Layer) []int {
	var slotted, plain []int
	for i, l := range layers {
		switch l.Type {
		case LayerSubject, LayerBobblehead, LayerFrame:
		default:
			continue
		}
		if l.Slot == SlotSubject1 || l.Slot == SlotSubject2 {
			slotted = append(slotted, i)
			continue
		}
		if l.Type != LayerFrame {
			plain = append(plain, i)
		}
	}
	if len(slotted) >= 2 {
		return slotted[:2]
	}
	if len(plain) >= 2 {
		return plain[:2]
	}
	return nil
}

func aspectTall(aspect string) bool {
	w, h := aspectRatio(aspect)
	return h > w
}

func capFrac(v, max float64) float64 {
	if v == 0 || v > max {
		return max
	}
	return v
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func cloneVariant(v Variant) Variant {
	out := v
	out.Layers = append([]Layer(nil), v.Layers...)
	return out
}
