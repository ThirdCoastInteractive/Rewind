package thumbnail_api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/internal/poster"
)

func TestReadThumbnailSignalsEmptyOrJSON(t *testing.T) {
	cases := []struct {
		name    string
		body    *string
		rev     int
		at      float64
		wantErr bool
	}{
		{name: "nil body", rev: 0, at: 0},
		{name: "empty", body: strptr(""), rev: 0, at: 0},
		{name: "whitespace", body: strptr(" \n\t"), rev: 0, at: 0},
		{name: "signals", body: strptr(`{"thumbRev":4,"thumbTime":1.25,"thumbEditJSON":"","Size":"short"}`), rev: 4, at: 1.25},
		{name: "object", body: strptr(`{}`), rev: 0, at: 0},
		{name: "broken", body: strptr(`{`), wantErr: true},
		{name: "array", body: strptr(`[]`), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req *http.Request
			if tc.body == nil {
				req = httptest.NewRequest(http.MethodPost, "/stitch/thumbnails/x/layers?type=frame", nil)
			} else {
				req = httptest.NewRequest(http.MethodPost, "/stitch/thumbnails/x/layers?type=frame", strings.NewReader(*tc.body))
			}
			sig, err := readThumbnailSignals(req)
			if tc.wantErr {
				httpErr, ok := err.(*echo.HTTPError)
				if !ok || httpErr.Code != 400 || httpErr.Message != "invalid thumbnail signals" {
					t.Fatalf("error = %#v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if sig.Rev != tc.rev || sig.Time != tc.at {
				t.Fatalf("rev=%d time=%v", sig.Rev, sig.Time)
			}
			if tc.name == "signals" && sig.Size != "short" {
				t.Fatalf("size = %q", sig.Size)
			}
		})
	}
}

func TestLayerInputDefaults(t *testing.T) {
	spec := poster.Spec{Size: []int{1280, 720}, Video: "vid-1"}
	frame, err := layerInputFor("frame", spec, 1.5)
	if err != nil {
		t.Fatal(err)
	}
	if frame["type"] != "frame" || frame["video"] != "vid-1" || frame["t"] != 1.5 {
		t.Fatalf("frame = %#v", frame)
	}
	box, _ := frame["box"].([]float64)
	crop, _ := frame["crop"].([]float64)
	if len(box) != 4 || box[2] != 1280 || box[3] != 720 || len(crop) != 4 || crop[2] != 1920 || crop[3] != 1080 {
		t.Fatalf("frame box/crop = %#v %#v", frame["box"], frame["crop"])
	}

	inherited := poster.Spec{Size: []int{1280, 720}, Layers: []poster.Layer{{Type: "frame", Video: "from-layer"}}}
	frame, err = layerInputFor("frame", inherited, 0)
	if err != nil || frame["video"] != "from-layer" || frame["t"] != 0.0 {
		t.Fatalf("inherited frame = %#v err=%v", frame, err)
	}

	text, err := layerInputFor("text", spec, 0)
	if err != nil {
		t.Fatal(err)
	}
	words, _ := text["words"].([][]any)
	if text["anchor"] != "center" || text["size"] != 120.0 || len(words) != 1 || len(words[0]) != 2 || words[0][0] != "EDIT ME" || words[0][1] != nil {
		t.Fatalf("text = %#v", text)
	}
	xy, _ := text["xy"].([]float64)
	if len(xy) != 2 || xy[0] != 640 || xy[1] != 80 || text["maxw"] != 900.0 {
		t.Fatalf("text place = %#v maxw=%v", text["xy"], text["maxw"])
	}

	shortText, err := layerInputFor("text", poster.Spec{Size: []int{1080, 1920}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	shortXY, _ := shortText["xy"].([]float64)
	if len(shortXY) != 2 || shortXY[1] != 200 || shortText["maxw"] != 830.0 {
		t.Fatalf("portrait text defaults = xy:%v maxw:%v", shortXY, shortText["maxw"])
	}
	encoded, err := json.Marshal(shortText)
	if err != nil {
		t.Fatal(err)
	}
	var portraitLayer poster.Layer
	if err = json.Unmarshal(encoded, &portraitLayer); err != nil {
		t.Fatal(err)
	}
	if safe := poster.CheckSafeZone(poster.Spec{Size: []int{1080, 1920}, Layers: []poster.Layer{portraitLayer}}, nil); !safe.OK {
		t.Fatalf("new portrait text defaults must render inside safe zone: %+v", safe.Problems)
	}

	bar, err := layerInputFor("bar", spec, 0)
	if err != nil {
		t.Fatal(err)
	}
	barBox, _ := bar["box"].([]float64)
	if len(barBox) != 4 || barBox[0] != 634 || barBox[1] != 0 || barBox[2] != 12 || barBox[3] != 720 {
		t.Fatalf("bar = %#v", bar["box"])
	}

	if _, err = layerInputFor("bgblur", spec, 0); err == nil {
		t.Fatal("bgblur was accepted")
	}
	httpErr, ok := err.(*echo.HTTPError)
	if !ok || httpErr.Code != 422 {
		t.Fatalf("bgblur error = %#v", err)
	}
	if _, err = layerInputFor("frame", poster.Spec{}, 0); err == nil {
		t.Fatal("spec without size was accepted")
	}
}

func strptr(v string) *string { return &v }
