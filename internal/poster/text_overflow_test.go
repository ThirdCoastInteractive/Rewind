package poster

import (
	"context"
	"errors"
	"image"
	"strings"
	"testing"
)

func TestLandscapeTextOverflowReportsCanvasEdgeEvenWhenForced(t *testing.T) {
	spec := Spec{Size: []int{1920, 1080}, Layers: []Layer{{
		Type: "text", Words: []Word{{ptrString("BOTTOM"), nil}}, XY: []float64{300, 1060}, Size: 96,
	}}}
	_, err := RenderSpec(context.Background(), spec, nil, true)
	var renderErr *RenderError
	if !errors.As(err, &renderErr) {
		t.Fatalf("expected forced render to reject text outside the canvas, got %v", err)
	}
	if got := strings.Join(renderErr.SafeZone.Problems, " "); !strings.Contains(got, "canvas bottom by") || !strings.Contains(got, "px") {
		t.Fatalf("missing per-edge pixel overflow: %q", got)
	}
}

func TestTextInsideLandscapeCanvasRenders(t *testing.T) {
	spec := Spec{Size: []int{1920, 1080}, Layers: []Layer{{
		Type: "text", Words: []Word{{ptrString("INSIDE"), nil}}, XY: []float64{100, 100}, Size: 96,
	}}}
	result, err := RenderSpec(context.Background(), spec, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Width != 1920 || result.Height != 1080 || len(result.JPEG) == 0 {
		t.Fatalf("unexpected render result: %+v", result)
	}
}

func TestPortraitTextSafeZoneOverflowUsesRenderedPixels(t *testing.T) {
	spec := Spec{Size: []int{1080, 1920}, Layers: []Layer{{
		Type: "text", Words: []Word{{ptrString("MARGIN"), nil}}, XY: []float64{400, 1440}, Size: 72,
	}}}
	_, err := RenderSpec(context.Background(), spec, nil, true)
	var renderErr *RenderError
	if !errors.As(err, &renderErr) {
		t.Fatalf("expected safe-zone overflow to fail even when forced, got %v", err)
	}
	if got := strings.Join(renderErr.SafeZone.Problems, " "); !strings.Contains(got, "safe-zone bottom by") {
		t.Fatalf("expected safe-zone-only bottom overflow, got %q", got)
	}
}

func TestRenderedTextBoundsIncludeOutlineShadowRotationAndMultipleWords(t *testing.T) {
	rotation, dx, dy, opacity := 27.0, 64.0, -63.0, 180.0
	spec := Spec{Size: []int{1920, 1080}, Layers: []Layer{{
		Type:  "text",
		Words: []Word{{ptrString("TWO"), nil}, {ptrString("WORDS"), nil}},
		XY:    []float64{400, 300},
		Size:  90,
		Effect: Style{
			Rotation:     &rotation,
			OutlineStack: []OutlineStroke{{Color: "#000000", Width: 40}, {Color: "#ff0000", Width: 30}},
			Shadow:       &Shadow{DX: &dx, DY: &dy, Opacity: &opacity},
		},
	}}}
	layer := spec.Layers[0]
	got, err := renderedTextBounds(spec, layer)
	if err != nil {
		t.Fatal(err)
	}
	img, err := renderTextLayer(layer, defaultThumbnailTextStyle(spec))
	if err != nil {
		t.Fatal(err)
	}
	if got.Dx() != img.Bounds().Dx() || got.Dy() != img.Bounds().Dy() || got.Min != image.Pt(400, 300) {
		t.Fatalf("bounds do not match the fully rendered/rotated ink: bounds=%v image=%v", got, img.Bounds())
	}
	if got.Dx() <= 200 || got.Dy() <= 90 {
		t.Fatalf("expected word sequence, outline, shadow and rotation in bounds: %v", got)
	}
}

func TestUnsupportedShadowBlurFailsClearly(t *testing.T) {
	blur := 8.0
	spec := Spec{Size: []int{1920, 1080}, Layers: []Layer{{
		Type: "text", Words: []Word{{ptrString("BLUR"), nil}}, XY: []float64{100, 100}, Size: 90,
		Effect: Style{Shadow: &Shadow{Blur: &blur}},
	}}}
	_, err := RenderSpec(context.Background(), spec, nil, false)
	if err == nil || !strings.Contains(err.Error(), "shadow blur is unsupported") {
		t.Fatalf("unsupported shadow blur was silently ignored: %v", err)
	}
}

func TestNamedFontDoesNotSilentlyFallBack(t *testing.T) {
	_, err := openFace(Style{Name: "Definitely Missing Thumbnail Typeface"})
	if err == nil || !strings.Contains(err.Error(), "font") {
		t.Fatalf("missing named font must fail explicitly, got %v", err)
	}
}

func TestWordHighlightPaddingIsIncludedInRenderedBounds(t *testing.T) {
	size := 80.0
	style := Style{FontSize: &size, HighlightBox: &HighlightBox{Color: "#ff0000", Pad: []float64{96, 72}}}
	words := []Word{{ptrString("BOX"), ptrString("box")}}
	img, err := renderLayerTextWrapped([]string{"BOX"}, words, style, 0)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() < 100 || img.Bounds().Dy() < 80 {
		t.Fatalf("highlight padding was clipped from the output: %v", img.Bounds())
	}
}

func TestLayerMaxWidthWrapsWordsWithoutShrinkingFont(t *testing.T) {
	size := 84.0
	style := Style{FontSize: &size}
	one, err := renderLayerText([]string{"LONG"}, nil, style)
	if err != nil {
		t.Fatal(err)
	}
	second, err := renderLayerText([]string{"WORDS"}, nil, style)
	if err != nil {
		t.Fatal(err)
	}
	words := []string{"LONG", "WORDS"}
	typed := []Word{{ptrString("LONG"), nil}, {ptrString("WORDS"), nil}}
	maxWidth := max(one.Bounds().Dx(), second.Bounds().Dx()) + 2
	wrapped, err := renderLayerTextWrapped(words, typed, style, float64(maxWidth))
	if err != nil {
		t.Fatal(err)
	}
	if wrapped.Bounds().Dx() > maxWidth || wrapped.Bounds().Dy() <= one.Bounds().Dy() {
		t.Fatalf("maxw should wrap words at the same font size: one=%v wrapped=%v", one.Bounds(), wrapped.Bounds())
	}
}
