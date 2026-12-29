package encode

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"thirdcoast.systems/rewind/internal/stitch"
)

// RegionEffectGraph reads the labeled input (no brackets, e.g. "0:v") and writes [v].
// frameW and frameH are the real frame. Coordinates are already in that pixel space.
func RegionEffectGraph(input string, overlays []stitch.Overlay, frameW, frameH int) (string, error) {
	if input == "" || strings.ContainsAny(input, "[]';,\\ \t\r\n") {
		return "", fmt.Errorf("invalid input label %q", input)
	}
	if frameW < 2 || frameH < 2 {
		return "", fmt.Errorf("frame is too small")
	}
	active := make([]stitch.Overlay, 0, len(overlays))
	for _, o := range overlays {
		if strings.TrimSpace(o.Effect) == "" {
			continue
		}
		active = append(active, o)
	}
	if len(active) == 0 {
		return fmt.Sprintf("[%s]null[v]", input), nil
	}
	parts := make([]string, 0, len(active))
	current := input
	for i, o := range active {
		part, next, err := regionGraph(o, current, i, i == len(active)-1, frameW, frameH)
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
		current = next
	}
	return strings.Join(parts, ";"), nil
}

// windowOverlay clips an intersecting overlay to a half-open render window.
// Sample both cuts so the motion in a proxy, range export or single frame
// matches the corresponding instant of the full render.
func windowOverlay(o stitch.Overlay, start, end int64) stitch.Overlay {
	lo, hi := max(o.StartUS, start), min(o.EndUS, end)
	at := func(t int64) stitch.OverlayKeyframe {
		prev := stitch.OverlayKeyframe{AtUS: o.StartUS, X: o.X, Y: o.Y}
		for _, k := range o.Keyframes {
			if k.AtUS > t {
				u := float64(t-prev.AtUS) / float64(k.AtUS-prev.AtUS)
				return stitch.OverlayKeyframe{AtUS: t, X: prev.X + u*(k.X-prev.X), Y: prev.Y + u*(k.Y-prev.Y)}
			}
			prev = k
		}
		prev.AtUS = t
		return prev
	}
	if len(o.Keyframes) > 0 {
		first := at(lo)
		var frames []stitch.OverlayKeyframe
		last := lo
		for _, k := range o.Keyframes {
			if k.AtUS <= lo {
				continue
			}
			if k.AtUS >= hi {
				if hi-1 <= last {
					break
				}
				k = at(hi - 1)
			}
			last = k.AtUS
			k.AtUS -= start
			frames = append(frames, k)
		}
		if o.Kind == "polygon" {
			o.Points = slices.Clone(o.Points)
			for i := range o.Points {
				o.Points[i].X += first.X - o.X
				o.Points[i].Y += first.Y - o.Y
			}
		}
		o.X, o.Y, o.Keyframes = first.X, first.Y, frames
	}
	o.StartUS, o.EndUS = lo-start, hi-start
	return o
}

// ScaleRegionOverlay maps canvas-pixel geometry onto a smaller preview frame.
func ScaleRegionOverlay(o stitch.Overlay, srcW, srcH, dstW, dstH int) stitch.Overlay {
	if srcW == dstW && srcH == dstH || srcW == 0 || srcH == 0 {
		return o
	}
	sx := float64(dstW) / float64(srcW)
	sy := float64(dstH) / float64(srcH)
	o.X *= sx
	o.Y *= sy
	o.Width *= sx
	o.Height *= sy
	switch o.Effect {
	case "blur":
		o.Amount = max(0.1, o.Amount*sy)
	case "pixelate", "mosaic":
		o.Amount = max(2, math.Round(o.Amount*sy))
	}
	if len(o.Points) > 0 {
		points := make([]stitch.Point, len(o.Points))
		for i, p := range o.Points {
			p.X *= sx
			p.Y *= sy
			points[i] = p
		}
		o.Points = points
	}
	if len(o.Keyframes) > 0 {
		frames := make([]stitch.OverlayKeyframe, len(o.Keyframes))
		for i, frame := range o.Keyframes {
			frame.X *= sx
			frame.Y *= sy
			frames[i] = frame
		}
		o.Keyframes = frames
	}
	return o
}

func regionGraph(o stitch.Overlay, input string, index int, last bool, frameW, frameH int) (string, string, error) {
	if err := validateRegion(o); err != nil {
		return "", "", err
	}
	kind, err := regionKind(o.Kind)
	if err != nil {
		return "", "", fmt.Errorf("overlay %q: %w", o.ID, err)
	}
	effect := strings.ToLower(strings.TrimSpace(o.Effect))
	out := "v"
	if !last {
		out = fmt.Sprintf("re%d", index)
	}
	move, err := regionMotion(o)
	if err != nil {
		return "", "", err
	}
	if effect == "delogo" {
		if kind != "rectangle" {
			return "", "", fmt.Errorf("overlay %q: %s cannot use delogo", o.ID, kind)
		}
		args, err := delogoArgs(move, o.Width, o.Height, frameW, frameH, o.StartUS, o.EndUS)
		if err != nil {
			return "", "", fmt.Errorf("overlay %q: %w", o.ID, err)
		}
		return fmt.Sprintf("[%s]delogo=%s[%s]", input, args, out), out, nil
	}
	cropW, err := evenCrop(o.Width, frameW)
	if err != nil {
		return "", "", fmt.Errorf("overlay %q: %w", o.ID, err)
	}
	cropH, err := evenCrop(o.Height, frameH)
	if err != nil {
		return "", "", fmt.Errorf("overlay %q: %w", o.ID, err)
	}
	fx, err := effectChain(effect, o.Amount, cropW, cropH)
	if err != nil {
		return "", "", fmt.Errorf("overlay %q: %w", o.ID, err)
	}
	mask, err := alphaMask(kind, o, cropW, cropH)
	if err != nil {
		return "", "", err
	}
	crop, overlayX, overlayY, err := cropPlacement(move, cropW, cropH, frameW, frameH)
	if err != nil {
		return "", "", fmt.Errorf("overlay %q: %w", o.ID, err)
	}
	chain := crop + "," + fx
	if mask != "" {
		chain += "," + mask
	}
	base := fmt.Sprintf("re%ds0", index)
	fork := fmt.Sprintf("re%ds1", index)
	fxLabel := fmt.Sprintf("re%dfx", index)
	overlay := overlayArgs(overlayX, overlayY, move.animated, o.StartUS, o.EndUS)
	part := fmt.Sprintf("[%s]split[%s][%s];[%s]%s[%s];[%s][%s]%s[%s]",
		input, base, fork, fork, chain, fxLabel, base, fxLabel, overlay, out)
	return part, out, nil
}

func validateRegion(o stitch.Overlay) error {
	if o.StartUS < 0 || o.EndUS <= o.StartUS {
		return fmt.Errorf("overlay %q: invalid time range", o.ID)
	}
	if !finite(o.X) || !finite(o.Y) || !finite(o.Width) || !finite(o.Height) || !finite(o.Opacity) || o.Width <= 0 || o.Height <= 0 || o.Opacity < 0 || o.Opacity > 1 {
		return fmt.Errorf("overlay %q: invalid geometry", o.ID)
	}
	return nil
}

func regionKind(kind string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "rectangle", "rect":
		return "rectangle", nil
	case "ellipse", "polygon":
		return strings.ToLower(strings.TrimSpace(kind)), nil
	default:
		return "", fmt.Errorf("unsupported region kind %q", kind)
	}
}

func effectChain(effect string, amount float64, cropW, cropH int) (string, error) {
	switch effect {
	case "blur":
		return "gblur=sigma=" + strconv.FormatFloat(amount, 'f', 3, 64), nil
	case "pixelate":
		block := clampBlock(int(math.Round(amount)), cropW, cropH)
		return fmt.Sprintf("pixelize=w=%d:h=%d", block, block), nil
	case "mosaic":
		block := clampBlock(int(math.Round(amount)), cropW, cropH)
		smallW := cropW / block
		smallH := cropH / block
		if smallW < 1 {
			smallW = 1
		}
		if smallH < 1 {
			smallH = 1
		}
		return fmt.Sprintf("scale=%d:%d:flags=neighbor,scale=%d:%d:flags=neighbor", smallW, smallH, cropW, cropH), nil
	default:
		return "", fmt.Errorf("unknown effect %q", effect)
	}
}

func clampBlock(block, cropW, cropH int) int {
	if block < 1 {
		block = 1
	}
	half := cropW / 2
	if cropH/2 < half {
		half = cropH / 2
	}
	if half < 1 {
		half = 1
	}
	if block > half {
		block = half
	}
	return block
}

func alphaMask(kind string, o stitch.Overlay, cropW, cropH int) (string, error) {
	switch kind {
	case "rectangle":
		if o.Opacity < 1 {
			return "format=rgba,colorchannelmixer=aa=" + fmtPos(o.Opacity), nil
		}
		return "", nil
	case "ellipse":
		return ellipseMask(cropW, cropH, o.Opacity), nil
	case "polygon":
		return polygonMask(o)
	default:
		return "", fmt.Errorf("overlay %q: unsupported region kind %q", o.ID, kind)
	}
}

func ellipseMask(cropW, cropH int, opacity float64) string {
	cx := fmtPos(float64(cropW) / 2)
	cy := fmtPos(float64(cropH) / 2)
	alpha := fmt.Sprintf("if(lte(pow((X-%s)/%s,2)+pow((Y-%s)/%s,2),1),%s,0)", cx, cx, cy, cy, fmtPos(opacity*255))
	return "format=rgba,geq=r='r(X,Y)':g='g(X,Y)':b='b(X,Y)':a='" + alpha + "'"
}

func polygonMask(o stitch.Overlay) (string, error) {
	if len(o.Points) < 3 {
		return "", fmt.Errorf("overlay %q: polygon needs at least 3 points", o.ID)
	}
	if len(o.Points) > 24 {
		return "", fmt.Errorf("overlay %q: polygon has more than 24 points", o.ID)
	}
	terms := make([]string, len(o.Points))
	for i, a := range o.Points {
		b := o.Points[(i+1)%len(o.Points)]
		if !finite(a.X) || !finite(a.Y) || !finite(b.X) || !finite(b.Y) {
			return "", fmt.Errorf("overlay %q: invalid polygon point", o.ID)
		}
		terms[i] = edgeTerm(a.X-o.X, a.Y-o.Y, b.X-o.X, b.Y-o.Y)
	}
	alpha := fmt.Sprintf("if(eq(mod(%s,2),1),%s,0)", strings.Join(terms, "+"), fmtPos(o.Opacity*255))
	return "format=rgba,geq=r='r(X,Y)':g='g(X,Y)':b='b(X,Y)':a='" + alpha + "'", nil
}

func edgeTerm(x1, y1, x2, y2 float64) string {
	sx1, sy1, sx2, sy2 := fmtPos(x1), fmtPos(y1), fmtPos(x2), fmtPos(y2)
	return fmt.Sprintf("if(eq(gt(%s,Y),gt(%s,Y)),0,if(lt(X,%s+(Y-%s)*if(eq(%s,%s),0,(%s-%s)/(%s-%s))),1,0))",
		sy1, sy2, sx1, sy1, sy2, sy1, sx2, sx1, sy2, sy1)
}

type motion struct {
	animated bool
	x, y     float64
	xExpr    string
	yExpr    string
}

type posKnot struct {
	at   int64
	t    float64
	x, y float64
}

func regionMotion(o stitch.Overlay) (motion, error) {
	knots := []posKnot{{at: o.StartUS, t: float64(o.StartUS) / 1e6, x: o.X, y: o.Y}}
	frames := append([]stitch.OverlayKeyframe(nil), o.Keyframes...)
	sort.SliceStable(frames, func(i, j int) bool { return frames[i].AtUS < frames[j].AtUS })
	for _, frame := range frames {
		if !finite(frame.X) || !finite(frame.Y) {
			return motion{}, fmt.Errorf("overlay %q: invalid keyframe", o.ID)
		}
		if frame.AtUS < o.StartUS {
			continue
		}
		if frame.AtUS <= knots[len(knots)-1].at {
			knots[len(knots)-1].x = frame.X
			knots[len(knots)-1].y = frame.Y
			continue
		}
		knots = append(knots, posKnot{at: frame.AtUS, t: float64(frame.AtUS) / 1e6, x: frame.X, y: frame.Y})
	}
	if len(knots) == 1 {
		return motion{x: knots[0].x, y: knots[0].y}, nil
	}
	return motion{animated: true, xExpr: lerpAxis(knots, true), yExpr: lerpAxis(knots, false)}, nil
}

func lerpAxis(knots []posKnot, useX bool) string {
	value := func(k posKnot) float64 {
		if useX {
			return k.x
		}
		return k.y
	}
	expr := fmtPos(value(knots[len(knots)-1]))
	for i := len(knots) - 2; i >= 0; i-- {
		dt := knots[i+1].t - knots[i].t
		if dt == 0 {
			continue
		}
		expr = fmt.Sprintf("if(lt(t,%s),%s+(%s)*(t-%s)/%s,%s)",
			fmtSec(knots[i+1].t), fmtPos(value(knots[i])), fmtPos(value(knots[i+1])-value(knots[i])), fmtSec(knots[i].t), fmtSec(dt), expr)
	}
	return expr
}

func cropPlacement(move motion, cropW, cropH, frameW, frameH int) (crop, overlayX, overlayY string, err error) {
	if !move.animated {
		x, err := clampPlace(move.x, 0, frameW-cropW)
		if err != nil {
			return "", "", "", err
		}
		y, err := clampPlace(move.y, 0, frameH-cropH)
		if err != nil {
			return "", "", "", err
		}
		xs, ys := strconv.Itoa(x), strconv.Itoa(y)
		return fmt.Sprintf("crop=w=%d:h=%d:x=%s:y=%s", cropW, cropH, xs, ys), xs, ys, nil
	}
	crop = fmt.Sprintf("crop=w=%d:h=%d:x='max(0,min(%s,in_w-%d))':y='max(0,min(%s,in_h-%d))'", cropW, cropH, move.xExpr, cropW, move.yExpr, cropH)
	overlayX = fmt.Sprintf("max(0,min(%s,main_w-%d))", move.xExpr, cropW)
	overlayY = fmt.Sprintf("max(0,min(%s,main_h-%d))", move.yExpr, cropH)
	return crop, overlayX, overlayY, nil
}

func delogoArgs(move motion, width, height float64, frameW, frameH int, start, end int64) (string, error) {
	w, err := delogoDim(width, frameW)
	if err != nil {
		return "", err
	}
	h, err := delogoDim(height, frameH)
	if err != nil {
		return "", err
	}
	enable := enableExpr(start, end)
	// delogo expressions accept t, not in_w. Clamp with the known frame size.
	if !move.animated {
		x, err := clampPlace(move.x, 1, frameW-w-1)
		if err != nil {
			return "", err
		}
		y, err := clampPlace(move.y, 1, frameH-h-1)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("x=%d:y=%d:w=%d:h=%d:enable='%s'", x, y, w, h, enable), nil
	}
	xExpr := fmt.Sprintf("max(1,min(%s,%d))", move.xExpr, frameW-w-1)
	yExpr := fmt.Sprintf("max(1,min(%s,%d))", move.yExpr, frameH-h-1)
	return fmt.Sprintf("x='%s':y='%s':w=%d:h=%d:enable='%s'", xExpr, yExpr, w, h, enable), nil
}

func delogoDim(size float64, frame int) (int, error) {
	usable := frame - 2
	if usable < 1 {
		return 0, fmt.Errorf("frame is too small for delogo")
	}
	n := int(math.Round(size))
	if n < 1 {
		n = 1
	}
	if n > usable {
		n = usable
	}
	return n, nil
}

func overlayArgs(x, y string, animated bool, start, end int64) string {
	enable := enableExpr(start, end)
	if animated {
		return fmt.Sprintf("overlay=x='%s':y='%s':enable='%s'", x, y, enable)
	}
	return fmt.Sprintf("overlay=x=%s:y=%s:enable='%s'", x, y, enable)
}

func enableExpr(start, end int64) string {
	return fmt.Sprintf("gte(t,%s)*lt(t,%s)", fmtSec(float64(start)/1e6), fmtSec(float64(end)/1e6))
}

func evenCrop(size float64, frame int) (int, error) {
	maxEven := frame - frame%2
	if maxEven < 2 {
		return 0, fmt.Errorf("frame is too small")
	}
	n := int(math.Round(size))
	if n < 2 {
		n = 2
	}
	if n > maxEven {
		n = maxEven
	}
	if n%2 == 1 {
		if n+1 <= maxEven {
			n++
		} else {
			n--
		}
	}
	if n < 2 {
		return 0, fmt.Errorf("crop does not fit")
	}
	return n, nil
}

func clampPlace(v float64, lo, hi int) (int, error) {
	if !finite(v) || hi < lo {
		return 0, fmt.Errorf("region does not fit")
	}
	n := int(math.Round(v))
	if n < lo {
		return lo, nil
	}
	if n > hi {
		return hi, nil
	}
	return n, nil
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func fmtPos(v float64) string {
	return strconv.FormatFloat(v, 'f', 3, 64)
}

func fmtSec(sec float64) string {
	return strconv.FormatFloat(sec, 'f', 6, 64)
}
