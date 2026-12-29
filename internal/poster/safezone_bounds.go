package poster

import "math"

// check_teaser uses these 1080x1920 bounds.
// The thumbnail checker still has its own inset.
const (
	FrameW      = 1080
	FrameH      = 1920
	RightNoGoX  = 918  // x > 918 is the right 15%
	BottomNoGoY = 1440 // y > 1440 is the bottom 25%
)

// NoGoHits reports whether box [x, y, w, h] enters the bottom or right no-go.
// A hit is any corner or the x/y extent past the bound. The bound itself is
// still safe: x+w == RightNoGoX and y+h == BottomNoGoY do not hit.
func NoGoHits(box [4]float64) (bottom, right bool) {
	x, y, w, h := box[0], box[1], box[2], box[3]
	if !finiteBound(x) || !finiteBound(y) || !finiteBound(w) || !finiteBound(h) {
		return false, false
	}
	x2, y2 := x+w, y+h
	if x2 < x {
		x, x2 = x2, x
	}
	if y2 < y {
		y, y2 = y2, y
	}
	if x > RightNoGoX || x2 > RightNoGoX {
		right = true
	}
	if y > BottomNoGoY || y2 > BottomNoGoY {
		bottom = true
	}
	return bottom, right
}

func finiteBound(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
