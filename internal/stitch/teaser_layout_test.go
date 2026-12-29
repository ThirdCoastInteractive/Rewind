package stitch

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestTeaserLayoutSplitFitAndNames(t *testing.T) {
	sideBySide := []TeaserCrop{{X: 0, Y: 0, Width: .5, Height: 1}, {X: .5, Y: 0, Width: .5, Height: 1}}
	for _, split := range []string{"", "50/50", "60/40", "35/65", "40/60", "50"} {
		layout := TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Split: split, Fit: "cover", Crops: sideBySide}
		if err := layout.Validate(); err != nil {
			t.Fatalf("split %q rejected existing 50/50 crops: %v", split, err)
		}
	}
	for input, want := range map[string]string{"50": "50/50", "35/65": "35/65", "40/60": "40/60"} {
		got, err := NormalizeTeaserSplit(input)
		if err != nil || got != want {
			t.Fatalf("normalize %q = %q, %v; want %q", input, got, err, want)
		}
	}
	named := TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Fit: "contain", Crops: []TeaserCrop{
		{Width: 1, Height: .6, Name: "screen"},
		{Y: .6, Width: 1, Height: .4, Name: "Warski cam"},
	}}
	if err := named.Validate(); err != nil {
		t.Fatal(err)
	}
	blanks := TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Crops: []TeaserCrop{{Width: 1, Height: .5}, {Y: .5, Width: 1, Height: .5}}}
	if err := blanks.Validate(); err != nil {
		t.Fatal(err)
	}
	dup := named
	dup.Crops[1].Name = "screen"
	if err := dup.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate name: %v", err)
	}
	for _, layout := range []TeaserLayout{
		{Mode: TeaserLayoutTwoSpeakers, Split: "90/10", Crops: sideBySide},
		{Mode: TeaserLayoutSingleSpeaker, Fit: "stretch", Crops: []TeaserCrop{{Width: 1, Height: 1}}},
	} {
		if err := layout.Validate(); err == nil {
			t.Fatalf("accepted %+v", layout)
		}
	}
	crops, err := TwoPaneSplitCrops("60/40")
	if err != nil {
		t.Fatal(err)
	}
	if len(crops) != 2 || crops[0].Width != 1 || crops[0].Height != 0.6 || crops[1].Y != 0.6 || crops[1].Height != 0.4 || crops[1].Width != 1 {
		t.Fatalf("60/40 crops: %+v", crops)
	}
	layout := TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Split: "60/40", Crops: crops}
	if err := layout.Validate(); err != nil {
		t.Fatal(err)
	}
	even, err := TwoPaneSplitCrops("50/50")
	if err != nil || even[0].Height != 0.5 || even[1].Y != 0.5 || even[1].Height != 0.5 {
		t.Fatalf("50/50 crops: %+v %v", even, err)
	}
	if _, err := TwoPaneSplitCrops("90/10"); err == nil || !strings.Contains(err.Error(), "20/80") {
		t.Fatalf("accepted out-of-range split crops: %v", err)
	}
	shorthand, err := TwoPaneSplitCrops("50")
	if err != nil || shorthand[0].Height != .5 || shorthand[1].Y != .5 {
		t.Fatalf("shorthand split crops: %+v %v", shorthand, err)
	}
	camSplit, err := CamTopPIPSplit(TeaserCrop{Width: 1, Height: 1}, 1920, 1080, 1080, 1920)
	if err != nil || camSplit != "31.640625/68.359375" {
		t.Fatalf("16:9 cam_top_pip split=%q err=%v", camSplit, err)
	}
	tall, err := CamTopPIPSplit(TeaserCrop{Width: 0.3, Height: 0.8}, 1920, 1080, 1080, 1920)
	if err != nil {
		t.Fatal(err)
	}
	top, _ := strconv.ParseFloat(strings.Split(tall, "/")[0], 64)
	if top <= 80 || top >= 100 {
		t.Fatalf("tall facecam split=%q", tall)
	}
	pip := TeaserLayout{Mode: TeaserLayoutPictureInPicture, Fit: "contain", Split: "60/40", Crops: []TeaserCrop{
		{Width: 1, Height: 1, Name: "scene"},
		{X: .66, Y: .62, Width: .32, Height: .36, Name: "host"},
	}}
	if err := pip.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, layout := range []TeaserLayout{
		{Mode: TeaserLayoutPictureInPicture, Crops: []TeaserCrop{{Width: 1, Height: 1}}},
		{Mode: TeaserLayoutPictureInPicture, Crops: []TeaserCrop{{Width: 1, Height: 1}, {Width: 1, Height: 1}, {Width: .2, Height: .2}}},
		{Mode: TeaserLayoutPictureInPicture, Split: "90/10", Crops: pip.Crops},
		{Mode: TeaserLayoutPictureInPicture, Fit: "stretch", Crops: pip.Crops},
	} {
		if err := layout.Validate(); err == nil {
			t.Fatalf("accepted %+v", layout)
		}
	}
	dupPIP := pip
	dupPIP.Crops = []TeaserCrop{pip.Crops[0], pip.Crops[1]}
	dupPIP.Crops[1].Name = "scene"
	if err := dupPIP.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate pip name: %v", err)
	}
	keyed := TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Split: "50/50", Crops: sideBySide, Keyframes: []TeaserKeyframe{
		{At: 0, Split: "50", Crops: sideBySide},
		{At: 4, Split: "60/40", Crops: crops},
	}}
	if err := keyed.Validate(); err != nil {
		t.Fatal(err)
	}
	if keyed.Keyframes[0].Split != "50/50" {
		t.Fatalf("keyframe shorthand was not normalized: %+v", keyed.Keyframes[0])
	}
	keyedRaw, err := json.Marshal(keyed)
	if err != nil {
		t.Fatal(err)
	}
	var copied TeaserLayout
	if err := json.Unmarshal(keyedRaw, &copied); err != nil || len(copied.Keyframes) != 2 || copied.Keyframes[1].At != 4 || copied.Keyframes[1].Split != "60/40" {
		t.Fatalf("clone %+v %v", copied.Keyframes, err)
	}
	badTimes := []TeaserLayout{
		{Mode: TeaserLayoutTwoSpeakers, Crops: sideBySide, Keyframes: []TeaserKeyframe{{At: -1, Crops: sideBySide}}},
		{Mode: TeaserLayoutTwoSpeakers, Crops: sideBySide, Keyframes: []TeaserKeyframe{{At: 2, Crops: sideBySide}, {At: 2, Crops: sideBySide}}},
		{Mode: TeaserLayoutTwoSpeakers, Crops: sideBySide, Keyframes: []TeaserKeyframe{{At: 1, Split: "90/10", Crops: sideBySide}}},
		{Mode: TeaserLayoutTwoSpeakers, Crops: sideBySide, Keyframes: []TeaserKeyframe{{At: 1, Crops: sideBySide[:1]}}},
	}
	for _, layout := range badTimes {
		if err := layout.Validate(); err == nil {
			t.Fatalf("accepted keyframe %+v", layout.Keyframes)
		}
	}
	raw, err := json.Marshal(TeaserLayout{
		Mode:  TeaserLayoutTwoSpeakers,
		Split: "60/40",
		Fit:   "contain",
		Crops: []TeaserCrop{{Width: 1, Height: 0.6, Name: "screen"}, {Y: 0.6, Width: 1, Height: 0.4, Name: "host"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, part := range []string{`"split":"60/40"`, `"fit":"contain"`, `"name":"screen"`, `"name":"host"`} {
		if !strings.Contains(text, part) {
			t.Fatalf("json missing %s: %s", part, text)
		}
	}
}
