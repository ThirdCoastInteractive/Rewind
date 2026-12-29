package stitch

import (
	"errors"
	"fmt"
	"math"
)

// stackPaneAspect is the 1080x960 half of a 1080x1920 teaser.
const stackPaneAspect = 1080.0 / 960.0

// hostCropPad grows a chosen host window so a hat or shoulders stay in frame.
const hostCropPad = 0.12

// ErrNoSecondHost means screen_hosts could not find a distinct second host.
// Callers that asked for an automatic pane count should fall back to two panes.
var ErrNoSecondHost = errors.New("no second host")

// RegionScore is one candidate crop and its CLIP similarities.
// Scores are cosine similarities, not probabilities.
type RegionScore struct {
	Crop    TeaserCrop
	Face    float64
	Content float64
}

// StackProposal is a two_speakers or screen_hosts layout guessed from one frame.
type StackProposal struct {
	Layout        TeaserLayout
	Confident     bool
	FaceScore     float64
	ContentScore  float64
	Margin        float64
	ContentSource string
}

// FacecamWindows returns square-on-screen webcam candidates along the edges.
// frameAspect is width/height. A corner cam is a small square in pixels.
func FacecamWindows(frameAspect float64) []TeaserCrop {
	if frameAspect < 0.5 || frameAspect > 4 {
		frameAspect = 16.0 / 9.0
	}
	const inset = 0.012
	var out []TeaserCrop
	// 0.36 is wide enough for a costume and shoulders. 20 face windows plus
	// the 8 watched windows stay at or under the 32-image CLIP batch.
	for _, w := range []float64{0.14, 0.20, 0.28, 0.36} {
		h := w * frameAspect
		if h <= 0.08 || h > 0.66 {
			continue
		}
		spots := [][2]float64{
			{inset, 1 - h - inset},
			{1 - w - inset, 1 - h - inset},
			{(1 - w) / 2, 1 - h - inset},
			{inset, inset},
			{1 - w - inset, inset},
		}
		for _, s := range spots {
			if c := fitCrop(s[0], s[1], w, h); c.Width > 0 {
				out = append(out, c)
			}
		}
	}
	return out
}

// WatchedWindows returns large screen regions that can hold a browser or player.
func WatchedWindows() []TeaserCrop {
	raw := []TeaserCrop{
		{X: 0, Y: 0, Width: 1, Height: 1},
		{X: 0.16, Y: 0, Width: 0.84, Height: 1},
		{X: 0, Y: 0, Width: 1, Height: 0.70},
		{X: 0.18, Y: 0.02, Width: 0.64, Height: 0.94},
		{X: 0.22, Y: 0.06, Width: 0.56, Height: 0.88},
		{X: 0.30, Y: 0.04, Width: 0.58, Height: 0.90},
		{X: 0.12, Y: 0.08, Width: 0.76, Height: 0.84},
		{X: 0.20, Y: 0, Width: 0.60, Height: 0.78},
	}
	out := make([]TeaserCrop, 0, len(raw))
	for _, c := range raw {
		if fitted := fitCrop(c.X, c.Y, c.Width, c.Height); fitted.Width > 0 {
			out = append(out, fitted)
		}
	}
	return out
}

// ContentBeside returns the largest clean rectangle opposite a corner cam.
// It prefers a crop whose pixel aspect is near the teaser's half pane.
func ContentBeside(face TeaserCrop, frameAspect float64) (TeaserCrop, bool) {
	if frameAspect <= 0 {
		frameAspect = 16.0 / 9.0
	}
	cx := face.X + face.Width/2
	cy := face.Y + face.Height/2
	slabs := []struct {
		ok bool
		c  TeaserCrop
	}{
		{cy > 0.65, TeaserCrop{X: 0, Y: 0, Width: 1, Height: face.Y}},
		{cy < 0.35, TeaserCrop{X: 0, Y: face.Y + face.Height, Width: 1, Height: 1 - (face.Y + face.Height)}},
		{cx > 0.65, TeaserCrop{X: 0, Y: 0, Width: face.X, Height: 1}},
		{cx < 0.35, TeaserCrop{X: face.X + face.Width, Y: 0, Width: 1 - (face.X + face.Width), Height: 1}},
	}
	bestScore := -1.0
	var best TeaserCrop
	found := false
	for _, s := range slabs {
		if !s.ok {
			continue
		}
		c := fitCrop(s.c.X, s.c.Y, s.c.Width, s.c.Height)
		if c.Width < 0.35 || c.Height < 0.35 {
			continue
		}
		area := c.Width * c.Height
		if area < 0.4 {
			continue
		}
		aspect := (c.Width / c.Height) * frameAspect
		fit := 1 - math.Min(1, math.Abs(math.Log(aspect/stackPaneAspect)))
		score := area * (0.35 + 0.65*fit)
		if score > bestScore {
			bestScore = score
			best = c
			found = true
		}
	}
	return best, found
}

// ExpandCrop grows a host crop by pad (about 0.12) of its width and height
// around its center, then clamps it inside the frame. A pixel-square webcam
// stays square. frameAspect is source width/height.
func ExpandCrop(c TeaserCrop, frameAspect, pad float64) TeaserCrop {
	if !finite(c.X) || !finite(c.Y) || !finite(c.Width) || !finite(c.Height) || c.Width <= 0 || c.Height <= 0 || !finite(pad) || pad <= 0 {
		return c
	}
	if !finite(frameAspect) || frameAspect <= 0 {
		frameAspect = 16.0 / 9.0
	}
	nw := c.Width * (1 + pad)
	nh := c.Height * (1 + pad)
	if math.Abs((c.Width/c.Height)*frameAspect-1) <= 0.02 {
		nh = nw * frameAspect
	}
	nx := c.X + c.Width/2 - nw/2
	ny := c.Y + c.Height/2 - nh/2
	fitted := fitCrop(nx, ny, nw, nh)
	if fitted.Width <= 0 {
		return c
	}
	return fitted
}

// ProposeStack picks a facecam crop and a watched-screen crop.
// faceRows are webcam-sized windows. watchRows are large screen windows.
// Crops are named host and screen. split is 50/50 or 60/40; empty means 50/50.
// Confident is true only when both regions win by a clear CLIP margin.
func ProposeStack(faceRows, watchRows []RegionScore, frameAspect float64, faceOnTop bool, split string) (StackProposal, error) {
	normalized, err := NormalizeTeaserSplit(split)
	if err != nil {
		return StackProposal{}, err
	}
	split = normalized
	if split == "" {
		split = "50/50"
	}
	if len(faceRows) == 0 {
		return StackProposal{}, fmt.Errorf("no facecam candidates")
	}
	if frameAspect <= 0 {
		frameAspect = 16.0 / 9.0
	}
	best, second := 0, -1
	bestScore, secondScore := math.Inf(-1), math.Inf(-1)
	for i, row := range faceRows {
		score := row.Face - row.Content
		if score > bestScore {
			second, secondScore = best, bestScore
			best, bestScore = i, score
		} else if score > secondScore {
			second, secondScore = i, score
		}
	}
	margin := bestScore
	if second >= 0 && !math.IsInf(secondScore, 0) {
		margin = bestScore - secondScore
	}
	face := faceRows[best].Crop
	if split == "cam_top_pip" {
		faceOnTop = true
		if frameAspect <= 0 {
			frameAspect = 16.0 / 9.0
		}
		const sourceHeight = 10000
		resolved, err := CamTopPIPSplit(face, int(math.Round(frameAspect*sourceHeight)), sourceHeight, 1080, 1920)
		if err != nil {
			return StackProposal{}, err
		}
		split = resolved
	}
	content := TeaserCrop{X: 0, Y: 0, Width: 1, Height: 1}
	contentScore := 0.0
	source := "full"
	if idx, ok := pickWatched(watchRows, face); ok {
		content = watchRows[idx].Crop
		contentScore = watchRows[idx].Content
		source = "clip"
	} else if beside, ok := ContentBeside(face, frameAspect); ok {
		content = beside
		source = "beside"
	}
	face = ExpandCrop(face, frameAspect, hostCropPad)
	face.Name = "host"
	content.Name = "screen"
	crops := []TeaserCrop{face, content}
	if !faceOnTop {
		crops = []TeaserCrop{content, face}
	}
	layout := TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Split: split, Crops: crops}
	if err := layout.Validate(); err != nil {
		return StackProposal{}, err
	}
	return StackProposal{
		Layout:        layout,
		Confident:     source == "clip" && bestScore >= 0.015 && margin >= 0.005,
		FaceScore:     faceRows[best].Face,
		ContentScore:  contentScore,
		Margin:        margin,
		ContentSource: source,
	}, nil
}

// ProposeScreenHosts picks a watched screen and two hosts.
// Crops are ordered screen, host A, host B and named screen, host_a, host_b.
// Host crops are expanded. ErrNoSecondHost means the caller should fall back to ProposeStack.
func ProposeScreenHosts(faceRows, watchRows []RegionScore, frameAspect float64) (StackProposal, error) {
	if len(faceRows) == 0 {
		return StackProposal{}, fmt.Errorf("no facecam candidates")
	}
	if frameAspect <= 0 || !finite(frameAspect) {
		frameAspect = 16.0 / 9.0
	}
	best := 0
	bestScore := math.Inf(-1)
	for i, row := range faceRows {
		score := row.Face - row.Content
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	hostA := faceRows[best]
	second := -1
	secondScore := math.Inf(-1)
	for i, row := range faceRows {
		if i == best {
			continue
		}
		score := row.Face - row.Content
		if score <= 0 {
			continue
		}
		if overlapOn(hostA.Crop, row.Crop) >= 0.25 || overlapOn(row.Crop, hostA.Crop) >= 0.25 {
			continue
		}
		if score > secondScore {
			second, secondScore = i, score
		}
	}
	if second < 0 {
		return StackProposal{}, ErrNoSecondHost
	}
	hostB := faceRows[second]
	screen := TeaserCrop{X: 0, Y: 0, Width: 1, Height: 1}
	contentScore := 0.0
	source := "full"
	if idx, ok := pickWatched(watchRows, hostA.Crop, hostB.Crop); ok {
		screen = watchRows[idx].Crop
		contentScore = watchRows[idx].Content
		source = "clip"
	} else if beside, ok := contentBesideBoth(hostA.Crop, hostB.Crop, frameAspect); ok {
		screen = beside
		source = "beside"
	}
	expandedA := ExpandCrop(hostA.Crop, frameAspect, hostCropPad)
	expandedB := ExpandCrop(hostB.Crop, frameAspect, hostCropPad)
	distinct := hostA.Crop != hostB.Crop && expandedA != expandedB
	screen.Name = "screen"
	expandedA.Name = "host_a"
	expandedB.Name = "host_b"
	layout := TeaserLayout{Mode: TeaserLayoutScreenHosts, Crops: []TeaserCrop{screen, expandedA, expandedB}}
	if err := layout.Validate(); err != nil {
		return StackProposal{}, err
	}
	confident := source == "clip" && hostA.Face-hostA.Content >= 0.01 && hostB.Face-hostB.Content >= 0.01 && distinct
	margin := bestScore
	if !math.IsInf(secondScore, 0) {
		margin = bestScore - secondScore
	}
	return StackProposal{
		Layout:        layout,
		Confident:     confident,
		FaceScore:     hostA.Face,
		ContentScore:  contentScore,
		Margin:        margin,
		ContentSource: source,
	}, nil
}

// contentBesideBoth returns a screen rectangle that clears both hosts.
func contentBesideBoth(a, b TeaserCrop, frameAspect float64) (TeaserCrop, bool) {
	bestScore := -1.0
	var best TeaserCrop
	found := false
	consider := func(c TeaserCrop) {
		if c.Width <= 0 || overlapOn(a, c) >= 0.35 || overlapOn(b, c) >= 0.35 {
			return
		}
		if c.Width < 0.35 || c.Height < 0.35 || c.Width*c.Height < 0.4 {
			return
		}
		aspect := (c.Width / c.Height) * frameAspect
		fit := 1 - math.Min(1, math.Abs(math.Log(aspect/stackPaneAspect)))
		score := c.Width * c.Height * (0.35 + 0.65*fit)
		if score > bestScore {
			bestScore = score
			best = c
			found = true
		}
	}
	if beside, ok := ContentBeside(a, frameAspect); ok {
		consider(beside)
	}
	if beside, ok := ContentBeside(b, frameAspect); ok {
		consider(beside)
	}
	minX := math.Min(a.X, b.X)
	minY := math.Min(a.Y, b.Y)
	maxX := math.Max(a.X+a.Width, b.X+b.Width)
	maxY := math.Max(a.Y+a.Height, b.Y+b.Height)
	for _, raw := range []TeaserCrop{
		{X: 0, Y: 0, Width: 1, Height: minY},
		{X: 0, Y: maxY, Width: 1, Height: 1 - maxY},
		{X: 0, Y: 0, Width: minX, Height: 1},
		{X: maxX, Y: 0, Width: 1 - maxX, Height: 1},
	} {
		consider(fitCrop(raw.X, raw.Y, raw.Width, raw.Height))
	}
	return best, found
}

func pickWatched(rows []RegionScore, hosts ...TeaserCrop) (int, bool) {
	best := -1
	bestScore := 0.0
	for i, row := range rows {
		blocked := false
		for _, host := range hosts {
			if overlapOn(host, row.Crop) >= 0.35 {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		score := row.Content - row.Face
		if score > bestScore {
			bestScore = score
			best = i
		}
	}
	return best, best >= 0
}

// overlapOn is the fraction of the facecam covered by the other crop.
func overlapOn(face, other TeaserCrop) float64 {
	area := face.Width * face.Height
	if area <= 0 {
		return 1
	}
	x0 := math.Max(face.X, other.X)
	y0 := math.Max(face.Y, other.Y)
	x1 := math.Min(face.X+face.Width, other.X+other.Width)
	y1 := math.Min(face.Y+face.Height, other.Y+other.Height)
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	return ((x1 - x0) * (y1 - y0)) / area
}

func fitCrop(x, y, w, h float64) TeaserCrop {
	if w <= 0 || h <= 0 {
		return TeaserCrop{}
	}
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x >= 1 || y >= 1 || w <= 0 || h <= 0 {
		return TeaserCrop{}
	}
	if x+w > 1 {
		w = 1 - x
	}
	if y+h > 1 {
		h = 1 - y
	}
	if w < 0.05 || h < 0.05 {
		return TeaserCrop{}
	}
	c := TeaserCrop{X: round4(x), Y: round4(y), Width: round4(w), Height: round4(h)}
	if c.X+c.Width > 1 {
		c.Width = round4(1 - c.X)
	}
	if c.Y+c.Height > 1 {
		c.Height = round4(1 - c.Y)
	}
	if c.Width <= 0 || c.Height <= 0 || c.X+c.Width > 1 || c.Y+c.Height > 1 {
		return TeaserCrop{}
	}
	return c
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
