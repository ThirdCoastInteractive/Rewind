package thumbs

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/poster"
)

type snapTestFrames struct{}

func (snapTestFrames) Grab(context.Context, string, float64, int) (image.Image, error) {
	return image.NewRGBA(image.Rect(0, 0, 1920, 1080)), nil
}

type snapTestFaces struct{}

func (snapTestFaces) Faces(context.Context, string, float64) ([]poster.Face, error) {
	return []poster.Face{{X: 420, Y: 300, W: 180, H: 200}}, nil
}

func TestValidateSpecRejectsBlurAndFourthFrame(t *testing.T) {
	base := `{"size":[1280,720],"layout":"split","quality":90,"layers":[]}`
	var spec map[string]any
	if err := json.Unmarshal([]byte(base), &spec); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		layers []any
		want   string
	}{
		{name: "blur", layers: []any{map[string]any{"type": "bgblur"}}, want: "blur is not allowed"},
		{name: "four frames", layers: []any{map[string]any{"type": "frame"}, map[string]any{"type": "frame"}, map[string]any{"type": "frame"}, map[string]any{"type": "frame"}}, want: "at most three"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec["layers"] = tc.layers
			raw, _ := json.Marshal(spec)
			if err := validateSpecJSON(raw, "yt"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestSnapLayerUsesNearestGuideOnce(t *testing.T) {
	spec := poster.Spec{Layout: "split", Size: []int{1280, 720}, Layers: []poster.Layer{{Type: "frame", Box: []float64{637, 357, 100, 100}}}}
	guides := snapLayer(&spec, 0)
	if len(guides) != 2 || guides[0] != "canvas centre" || guides[1] != "canvas centre" {
		t.Fatalf("expected horizontal and vertical center guides, got %#v", guides)
	}
	if spec.Layers[0].Box[0] != 640 || spec.Layers[0].Box[1] != 360 {
		t.Fatalf("snap did not land exactly on center: %#v", spec.Layers[0].Box)
	}
}

func TestSnapLayerUsesMappedFaceAndSafeZoneGuides(t *testing.T) {
	spec := poster.Spec{Layout: "stack916", Size: []int{1080, 1920}, Layers: []poster.Layer{{Type: "text", XY: []float64{199, 300}}}}
	guides := snapLayer(&spec, 0, poster.Box{X: 200, Y: 290, W: 100, H: 80})
	if len(guides) == 0 || guides[0] != "face 1 left" || spec.Layers[0].XY[0] != 200 {
		t.Fatalf("expected text to snap to mapped face edge, got guides=%#v xy=%#v", guides, spec.Layers[0].XY)
	}
	spec.Layers[0].XY = []float64{400, 160}
	guides = snapLayer(&spec, 0)
	if len(guides) == 0 || guides[0] != "safe zone top" {
		t.Fatalf("expected short safe-zone guide, got %#v", guides)
	}
}

func TestShortLayoutDefaultsToStack916(t *testing.T) {
	raw := json.RawMessage(`{"size":[1080,1920],"quality":90,"layers":[]}`)
	out, spec, err := applyThumbnailSpec("short", "", "", raw)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Layout != "stack916" || !strings.Contains(string(out), `"layout":"stack916"`) {
		t.Fatalf("short preset without a layout = %q (%s)", spec.Layout, out)
	}
	if _, spec, err = applyThumbnailSpec("yt", "", "", json.RawMessage(`{"size":[1280,720],"quality":90,"layers":[]}`)); err != nil || spec.Layout != "split" {
		t.Fatalf("yt default layout = %q err=%v", spec.Layout, err)
	}
	if _, spec, err = applyThumbnailSpec("short", "split", "", raw); err != nil || spec.Layout != "split" {
		t.Fatalf("explicit layout = %q err=%v", spec.Layout, err)
	}
	if !strings.Contains(string(defaultSpec("short", "", "kino")), `"layout":"stack916"`) {
		t.Fatal("defaultSpec dropped stack916")
	}
}

func TestFontSizeSurvivesSpecUpdate(t *testing.T) {
	raw := json.RawMessage(`{"size":[1080,1920],"quality":90,"layers":[{"type":"text","words":[["HELLO",null]],"xy":[120,240],"font_size":72,"maxw":800}]}`)
	out, spec, err := applyThumbnailSpec("short", "", "", raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Layers) != 1 || spec.Layers[0].Size != 72 {
		t.Fatalf("font size did not survive spec update: %#v", spec.Layers)
	}
	var stored poster.Spec
	if err = json.Unmarshal(out, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Layers[0].Size != 72 {
		t.Fatalf("stored size = %v", stored.Layers[0].Size)
	}
	sized := json.RawMessage(`{"size":[1280,720],"layout":"split","quality":90,"layers":[{"type":"text","words":[["KEEP",null]],"xy":[40,80],"size":64,"maxw":400}]}`)
	if _, spec, err = applyThumbnailSpec("yt", "", "", sized); err != nil || spec.Layers[0].Size != 64 {
		t.Fatalf("existing text size = %#v err=%v", spec.Layers, err)
	}
}

func TestStaleRevDoesNotApply(t *testing.T) {
	spec := map[string]any{"quality": 90.0, "layout": "split"}
	stale := 2
	err := mutateSpecIfCurrent(6, &stale, Actor{Name: "editor"}, spec, func(s map[string]any) error {
		s["quality"] = 40.0
		s["layout"] = "stack916"
		return nil
	})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !errors.Is(err, ErrConflict) || conflict.CurrentRev != 6 {
		t.Fatalf("stale rev error = %v", err)
	}
	if spec["quality"] != 90.0 || spec["layout"] != "split" {
		t.Fatalf("stale rev changed spec: %#v", spec)
	}
	current := 6
	if err = mutateSpecIfCurrent(6, &current, Actor{}, spec, func(s map[string]any) error {
		s["quality"] = 40.0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if spec["quality"] != 40.0 || spec["layout"] != "split" {
		t.Fatalf("current rev did not apply: %#v", spec)
	}
}

type blockingSuggestionFaces struct{}

func (blockingSuggestionFaces) Faces(ctx context.Context, _ string, _ float64) ([]poster.Face, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSuggestFacesUnavailableDoesNotBlock(t *testing.T) {
	start := time.Now()
	_, err := probeSuggestionFaces(context.Background(), blockingSuggestionFaces{}, "video", 1)
	if err == nil {
		t.Fatal("unavailable face detection returned faces")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("face probe blocked for %s", time.Since(start))
	}
}

func TestTryNudgeLiftsAShortFaceAndStaysPut(t *testing.T) {
	spec := poster.Spec{Size: []int{1080, 1920}, Layers: []poster.Layer{{
		Type: "frame", Fit: "contain", Box: []float64{0, 990, 1080, 930}, Video: "video", T: 4,
	}}}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{renderer: PosterRenderer{Frames: snapTestFrames{}, Faces: lowSnapFaces{}}}
	nudged, changed, err := svc.tryNudge(context.Background(), raw)
	if err != nil || !changed {
		t.Fatalf("nudge changed=%v err=%v", changed, err)
	}
	var fixed poster.Spec
	if err = json.Unmarshal(nudged, &fixed); err != nil {
		t.Fatal(err)
	}
	if fixed.Layers[0].Box[1] >= spec.Layers[0].Box[1] {
		t.Fatalf("frame was not lifted: %v", fixed.Layers[0].Box)
	}
	again, changed, err := svc.tryNudge(context.Background(), nudged)
	if err != nil || changed {
		t.Fatalf("second nudge changed=%v err=%v box=%v", changed, err, again)
	}
}

func TestTryNudgeSkipsWhenFacesAreUnavailable(t *testing.T) {
	raw := []byte(`{"size":[1080,1920],"layers":[{"type":"frame","box":[0,990,1080,930],"video":"video"}]}`)
	out, changed, err := (&Service{}).tryNudge(context.Background(), raw)
	if err == nil || changed || string(out) != string(raw) {
		t.Fatalf("missing faces changed=%v err=%v", changed, err)
	}
	if !strings.Contains(err.Error(), "face observations") {
		t.Fatal(err)
	}
}

type lowSnapFaces struct{}

func (lowSnapFaces) Faces(context.Context, string, float64) ([]poster.Face, error) {
	return []poster.Face{{X: 910, Y: 490, W: 100, H: 100}}, nil
}

func TestSnapFaceGuidesMapFaceThroughFrameLayer(t *testing.T) {
	layer := poster.Layer{Type: "frame", Video: "video", T: 4, Box: []float64{640, 0, 640, 720}, Crop: []float64{100, 0, 1920, 1080}, Fit: "cover"}
	spec := poster.Spec{Size: []int{1280, 720}, Layout: "split", Layers: []poster.Layer{layer}}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{renderer: PosterRenderer{Frames: snapTestFrames{}, Faces: snapTestFaces{}}}
	boxes := svc.snapFaceGuides(context.Background(), raw)
	frame, _ := (snapTestFrames{}).Grab(context.Background(), "video", 4, 1920)
	want, ok := poster.ResolveFaceBox(layer, poster.Face{X: 420, Y: 300, W: 180, H: 200}, frame)
	if !ok || len(boxes) != 1 || boxes[0] != want {
		t.Fatalf("face snap guide was not mapped through crop and output box: got=%#v want=%#v", boxes, want)
	}
}
