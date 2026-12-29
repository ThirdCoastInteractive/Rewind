package thumbtmpl

import (
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
)

//go:embed testdata/scratch_projects.json
var fixtureFS embed.FS

// ScratchSet is the live scratch projects created for template renders.
// They are owned by grokbot, are not in review, and are not scheduled.
type ScratchSet struct {
	OwnerID   string           `json:"owner_id"`
	OwnerName string           `json:"owner_name"`
	Projects  []ScratchProject `json:"projects"`
}

// ScratchProject points at a real archive frame. People is 1 or 2.
type ScratchProject struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	Show          string  `json:"show"`
	ShowCreatorID string  `json:"show_creator_id"`
	ChannelID     string  `json:"channel_id"`
	People        int     `json:"people"`
	VideoID       string  `json:"video_id"`
	T             float64 `json:"t"`
}

// LoadScratch reads the checked-in scratch project list.
func LoadScratch() (ScratchSet, error) {
	raw, err := fixtureFS.ReadFile("testdata/scratch_projects.json")
	if err != nil {
		return ScratchSet{}, err
	}
	var set ScratchSet
	if err := json.Unmarshal(raw, &set); err != nil {
		return ScratchSet{}, err
	}
	if len(set.Projects) < 6 {
		return ScratchSet{}, fmt.Errorf("scratch fixture has %d projects", len(set.Projects))
	}
	shows := map[string]bool{}
	for _, p := range set.Projects {
		if p.ID == "" || p.VideoID == "" || p.People < 1 {
			return ScratchSet{}, fmt.Errorf("scratch project %q is incomplete", p.Title)
		}
		shows[p.Show] = true
	}
	if len(shows) < 3 {
		return ScratchSet{}, fmt.Errorf("scratch fixture covers %d shows", len(shows))
	}
	return set, nil
}

// SyntheticKind selects a drawn fixture frame.
type SyntheticKind string

const (
	SynthOne    SyntheticKind = "one"
	SynthTwo    SyntheticKind = "two"
	SynthDetail SyntheticKind = "detail"
)

// SyntheticFrame draws a stand-in frame. The background is #204060 so a
// chroma cutout can key it. These are not archive frames.
func SyntheticFrame(kind SyntheticKind, w, h int) *image.RGBA {
	if w < 16 {
		w = 640
	}
	if h < 16 {
		h = 360
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{R: 0x20, G: 0x40, B: 0x60, A: 0xff}), image.Point{}, draw.Src)
	switch kind {
	case SynthTwo:
		fillEllipse(img, int(float64(w)*0.28), int(float64(h)*0.42), int(float64(w)*0.12), int(float64(h)*0.22), color.RGBA{R: 0xe8, G: 0xc4, B: 0xa0, A: 0xff})
		fillEllipse(img, int(float64(w)*0.72), int(float64(h)*0.42), int(float64(w)*0.12), int(float64(h)*0.22), color.RGBA{R: 0xc4, G: 0x96, B: 0x78, A: 0xff})
	case SynthDetail:
		fillEllipse(img, int(float64(w)*0.62), int(float64(h)*0.55), int(float64(w)*0.08), int(float64(h)*0.14), color.RGBA{R: 0xf2, G: 0xd2, B: 0x4a, A: 0xff})
	default:
		fillEllipse(img, int(float64(w)*0.55), int(float64(h)*0.42), int(float64(w)*0.16), int(float64(h)*0.28), color.RGBA{R: 0xe8, G: 0xc4, B: 0xa0, A: 0xff})
	}
	return img
}

func fillEllipse(img *image.RGBA, cx, cy, rx, ry int, c color.RGBA) {
	if rx < 1 {
		rx = 1
	}
	if ry < 1 {
		ry = 1
	}
	b := img.Bounds()
	for y := cy - ry; y <= cy+ry; y++ {
		for x := cx - rx; x <= cx+rx; x++ {
			if x < b.Min.X || y < b.Min.Y || x >= b.Max.X || y >= b.Max.Y {
				continue
			}
			dx := float64(x-cx) / float64(rx)
			dy := float64(y-cy) / float64(ry)
			if dx*dx+dy*dy <= 1 {
				img.SetRGBA(x, y, c)
			}
		}
	}
}
