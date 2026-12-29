package thumbs

import "testing"

func TestCoverSweepComparesFramedSourceViews(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		duplicate           bool
	}{
		{"separate hosts in one shot", `"crop":[80,120,960,1000],"mask":"subject"`, `"crop":[960,120,1840,1000],"mask":"subject"`, false},
		{"same crop moved and styled", `"crop":[0,0,960,1080],"box":[0,0,480,540]`, `"crop":[0,0,960,1080],"box":[480,50,640,720],"border":"#ff0"`, true},
		{"omitted and full clamped crop", `"fit":"contain"`, `"crop":[-50,-10,2000,1200]`, true},
		{"equivalent explicit and focused crop", `"crop":[840,0,1920,1080],"box":[0,0,400,400]`, `"crop_focus":[1,0.5],"box":[400,0,400,400]`, true},
		{"active semantic focus overrides stale crop", `"crop_focus":"center","crop":[0,0,960,1080],"box":[0,0,400,400]`, `"crop_focus":[0.5,0.5],"crop":[960,0,1920,1080],"box":[400,0,400,400]`, true},
		{"different cover fit focus", `"box":[0,0,400,400],"focus":[0,0.5]`, `"box":[400,0,400,400],"focus":[1,0.5]`, false},
		{"different source framing from panel aspect", `"place":{"anchor":"fill"}`, `"place":{"anchor":"left_panel"}`, false},
		{"independent crops focused on different faces", `"mask":"face","face_index":0`, `"mask":"face","face_index":1`, false},
		{"new mask asset for same subject region", `"mask":"subject","mask_asset_id":"a"`, `"mask":"subject","mask_asset_id":"b"`, true},
		{"invisible alternative layer", `"visible":true`, `"visible":false`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := []byte(`{"video":"v","layers":[{"type":"frame","video":"v","t":1,` + tc.first + `},{"type":"frame","t":1,` + tc.second + `}]}`)
			hold := rejectCoverSpec(spec, true)
			if (hold != nil) != tc.duplicate || hold != nil && hold.Check != "duplicate_frame" {
				t.Fatalf("duplicate=%v, hold=%#v", tc.duplicate, hold)
			}
		})
	}
}

func TestRejectCoverSpec(t *testing.T) {
	dup := []byte(`{"size":[1280,720],"layers":[{"type":"frame","video":"v","t":1},{"type":"frame","video":"v","t":1}]}`)
	if got := rejectCoverSpec(dup, true); got == nil || got.Check != "duplicate_frame" {
		t.Fatalf("duplicate %#v", got)
	}
	empty := []byte(`{"layers":[{"type":"frame","video":"","t":1}]}`)
	if got := rejectCoverSpec(empty, true); got == nil || got.Check != "empty_panel" {
		t.Fatalf("empty %#v", got)
	}
	outside := []byte(`{"size":[1280,720],"layers":[{"type":"text","box":[1200,0,200,40],"words":[["short",null]]}]}`)
	if got := rejectCoverSpec(outside, true); got == nil || got.Check != "text_outside" {
		t.Fatalf("outside %#v", got)
	}
	hook := []byte(`{"layers":[{"type":"text","words":[["one two three four five six seven eight nine",null]]}]}`)
	if got := rejectCoverSpec(hook, true); got == nil || got.Check != "hook_too_long" {
		t.Fatalf("hook %#v", got)
	}
	theme := []byte(`{"layers":[{"type":"text","color":"#FFD400","words":[["hello",null]]}]}`)
	if got := rejectCoverSpec(theme, true); got != nil {
		t.Fatalf("theme color rejected %#v", got)
	}
	white := []byte(`{"layers":[{"type":"text","color":"#ffffff","words":[["hello",null]]}]}`)
	if got := rejectCoverSpec(white, true); got != nil {
		t.Fatalf("white rejected %#v", got)
	}
	other := []byte(`{"layers":[{"type":"text","color":"#ff00aa","words":[["hello",null]]}]}`)
	if got := rejectCoverSpec(other, true); got == nil || got.Check != "text_color" {
		t.Fatalf("agent color %#v", got)
	}
	if got := rejectCoverSpec(other, false); got != nil {
		t.Fatalf("person color rejected %#v", got)
	}
}

func TestCoverInputVersionStable(t *testing.T) {
	raw := []byte(`{"layers":[]}`)
	if coverInputVersion(raw) != coverInputVersion(raw) || coverInputVersion(raw) == "" {
		t.Fatal("input version")
	}
}
