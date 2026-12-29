package stitch_api

import (
	"math"
	"net/url"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates"
)

func TestOverlayFromFormConvertsHumanUnitsWithoutLosingPrecision(t *testing.T) {
	for _, canvas := range []struct{ width, height int }{{1920, 1080}, {1080, 1920}, {100, 100}} {
		form := url.Values{
			"target_id": {"layer-1"}, "kind": {"text"}, "text": {"Hello"},
			"start_seconds": {"1.234567"}, "end_seconds": {"4.000001"},
			"x_percent": {"12.5"}, "y_percent": {"25"}, "width_percent": {"33.3"}, "height_percent": {"44.4"},
			"rotation": {"-2.5"}, "opacity_percent": {"80"}, "z": {"3"}, "font_size": {"48"}, "visible": {"true"},
		}
		overlay, err := overlayFromForm(form, canvas.width, canvas.height)
		if err != nil {
			t.Fatal(err)
		}
		if overlay.StartUS != 1_234_567 || overlay.EndUS != 4_000_001 {
			t.Fatalf("microsecond conversion = [%d,%d)", overlay.StartUS, overlay.EndUS)
		}
		wantX := 12.5 / 100 * float64(canvas.width)
		wantY := 25.0 / 100 * float64(canvas.height)
		wantW := 33.3 / 100 * float64(canvas.width)
		wantH := 44.4 / 100 * float64(canvas.height)
		if math.Abs(overlay.X-wantX) > 1e-9 || math.Abs(overlay.Y-wantY) > 1e-9 || math.Abs(overlay.Width-wantW) > 1e-9 || math.Abs(overlay.Height-wantH) > 1e-9 || math.Abs(overlay.Opacity-.8) > 1e-12 {
			t.Fatalf("canvas %dx%d geometry = %+v, want x=%g y=%g w=%g h=%g opacity=0.8", canvas.width, canvas.height, overlay, wantX, wantY, wantW, wantH)
		}
		if canvas.width == 100 && (math.Abs(overlay.X-240) < 1e-6 || math.Abs(overlay.X-192) < 1e-6) {
			t.Fatalf("100px canvas was treated as 1920: %+v", overlay)
		}
		if canvas.width == 1080 && math.Abs(overlay.X-240) < 1e-6 {
			t.Fatalf("1080px canvas was treated as 1920: %+v", overlay)
		}
	}
}

func TestOverlayFromFormKeepsLegacyRawUnits(t *testing.T) {
	form := url.Values{
		"kind": {"image"}, "start_us": {"1234567"}, "end_us": {"4000001"},
		"x": {"0.125"}, "y": {"0.25"}, "width": {"0.333"}, "height": {"0.444"},
		"rotation": {"0"}, "opacity": {"0.8"}, "z": {"2"}, "font_size": {"48"}, "visible": {"true"},
	}
	overlay, err := overlayFromForm(form, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if overlay.StartUS != 1_234_567 || overlay.EndUS != 4_000_001 || overlay.X != .125 || overlay.Width != .333 || overlay.Opacity != .8 {
		t.Fatalf("legacy raw-unit values changed: %+v", overlay)
	}
	pixels := url.Values{
		"kind": {"text"}, "start_us": {"0"}, "end_us": {"1"},
		"x": {"70"}, "y": {"880"}, "width": {"1780"}, "height": {"130"},
		"rotation": {"0"}, "opacity": {"0.8"}, "z": {"1"}, "font_size": {"48"}, "visible": {"true"},
	}
	stored, err := overlayFromForm(pixels, 1080, 1920)
	if err != nil {
		t.Fatal(err)
	}
	if stored.X != 70 || stored.Y != 880 || stored.Width != 1780 || stored.Height != 130 || stored.Opacity != .8 {
		t.Fatalf("raw pixel fields were scaled: %+v", stored)
	}
}

func TestOverlayFromFormRejectsNonFiniteSeconds(t *testing.T) {
	form := url.Values{
		"kind": {"text"}, "start_seconds": {"NaN"}, "end_seconds": {"2"},
		"x_percent": {"10"}, "y_percent": {"10"}, "width_percent": {"10"}, "height_percent": {"10"},
		"rotation": {"0"}, "opacity_percent": {"100"}, "z": {"0"}, "font_size": {"48"}, "visible": {"true"},
	}
	if _, err := overlayFromForm(form, 1920, 1080); err == nil {
		t.Fatal("expected NaN time input to be rejected")
	}
}

func TestOverlayFromFormAllowsGeometryOutsideTheCanvas(t *testing.T) {
	form := url.Values{
		"kind": {"text"}, "start_seconds": {"0"}, "end_seconds": {"1"},
		"x_percent": {"150"}, "y_percent": {"-10"}, "width_percent": {"250"}, "height_percent": {"0"},
		"rotation": {"0"}, "opacity_percent": {"100"}, "z": {"0"}, "font_size": {"12"}, "visible": {"true"},
	}
	overlay, err := overlayFromForm(form, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if overlay.X != 150 || overlay.Y != -10 || overlay.Width != 250 || overlay.Height != 0 || overlay.Opacity != 1 {
		t.Fatalf("outside-canvas geometry was clamped: %+v", overlay)
	}
}

func TestOverlayFromFormDefaultsMissingCanvas(t *testing.T) {
	form := url.Values{
		"kind": {"text"}, "start_seconds": {"0"}, "end_seconds": {"1"},
		"x_percent": {"10"}, "y_percent": {"10"}, "width_percent": {"10"}, "height_percent": {"10"},
		"rotation": {"0"}, "opacity_percent": {"50"}, "z": {"0"}, "font_size": {"12"}, "visible": {"true"},
	}
	overlay, err := overlayFromForm(form, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if overlay.X != 192 || overlay.Y != 108 || overlay.Width != 192 || overlay.Height != 108 || overlay.Opacity != .5 {
		t.Fatalf("unset canvas = %+v, want 10%% of 1920x1080 and opacity 0.5", overlay)
	}
}

func TestOverlayPercentRoundTripStaysWithinOnePixel(t *testing.T) {
	cases := []struct {
		width, height int
		x, y, w, h    float64
	}{
		{1920, 1080, 70, 880, 1780, 130},
		{1080, 1920, 70, 880, 400, 1300},
		{100, 100, 10, 25, 40, 5},
		{100, 100, 150, -20, 250, 0},
		{1920, 1080, .1, .2, .3, .1},
		{0, 0, 70, 88, 178, 13},
	}
	for _, tc := range cases {
		canvasW, canvasH := overlayFormCanvas(tc.width, tc.height)
		form := url.Values{
			"kind": {"text"}, "start_seconds": {"0"}, "end_seconds": {"1"},
			"x_percent":      {templates.OverlayAxisPercent(tc.x, canvasW)},
			"y_percent":      {templates.OverlayAxisPercent(tc.y, canvasH)},
			"width_percent":  {templates.OverlayAxisPercent(tc.w, canvasW)},
			"height_percent": {templates.OverlayAxisPercent(tc.h, canvasH)},
			"rotation":       {"1.5"}, "opacity_percent": {"80"}, "z": {"4"}, "font_size": {"48"}, "visible": {"true"},
		}
		got, err := overlayFromForm(form, tc.width, tc.height)
		if err != nil {
			t.Fatalf("canvas %dx%d: %v", tc.width, tc.height, err)
		}
		if math.Abs(got.X-tc.x) > 1 || math.Abs(got.Y-tc.y) > 1 || math.Abs(got.Width-tc.w) > 1 || math.Abs(got.Height-tc.h) > 1 {
			t.Fatalf("canvas %dx%d round trip = x=%g y=%g w=%g h=%g, want x=%g y=%g w=%g h=%g", tc.width, tc.height, got.X, got.Y, got.Width, got.Height, tc.x, tc.y, tc.w, tc.h)
		}
		if math.Abs(got.Opacity-.8) > 1e-12 || got.Rotation != 1.5 {
			t.Fatalf("opacity or rotation followed the pixel rule: %+v", got)
		}
	}
}

func TestOverlayFromFormStoresPictureCensorFields(t *testing.T) {
	form := url.Values{
		"kind": {"rectangle"}, "start_seconds": {"0"}, "end_seconds": {"2"},
		"x_percent": {"10"}, "y_percent": {"10"}, "width_percent": {"20"}, "height_percent": {"20"},
		"rotation": {"0"}, "opacity_percent": {"100"}, "z": {"1"}, "font_size": {"12"}, "visible": {"true"},
		"effect": {"blur"}, "amount": {"12.5"}, "keyframes": {"1.500000 100 80"},
	}
	overlay, err := overlayFromForm(form, 1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	if overlay.Effect != "blur" || overlay.Amount != 12.5 || len(overlay.Keyframes) != 1 {
		t.Fatalf("picture effect = %+v", overlay)
	}
	frame := overlay.Keyframes[0]
	if frame.AtUS != 1_500_000 || frame.X != 100 || frame.Y != 80 {
		t.Fatalf("keyframe = %+v", frame)
	}

	polygon := url.Values{
		"kind": {"polygon"}, "start_seconds": {"0"}, "end_seconds": {"2"},
		"x_percent": {"10"}, "y_percent": {"10"}, "width_percent": {"20"}, "height_percent": {"20"},
		"rotation": {"42"}, "opacity_percent": {"100"}, "z": {"1"}, "font_size": {"12"}, "visible": {"true"},
		"effect": {"pixelate"}, "amount": {"16"},
		"points": {"10,20\n30,20\n20,40"},
	}
	overlay, err = overlayFromForm(polygon, 1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	if len(overlay.Points) != 3 || overlay.Points[0].X != 10 || overlay.Points[0].Y != 20 || overlay.Points[1].X != 30 || overlay.Points[1].Y != 20 || overlay.Points[2].X != 20 || overlay.Points[2].Y != 40 {
		t.Fatalf("points = %+v", overlay.Points)
	}
	if overlay.X != 10 || overlay.Y != 20 || overlay.Width != 20 || overlay.Height != 20 || overlay.Rotation != 0 {
		t.Fatalf("polygon retained stale geometry instead of fitting its points: %+v", overlay)
	}
	polygon.Set("points", "10,20\n30,20")
	if _, err = overlayFromForm(polygon, 1920, 1080); err == nil {
		t.Fatal("polygon accepted two vertices")
	}
	polygon.Set("kind", "freehand")
	overlay, err = overlayFromForm(polygon, 1920, 1080)
	if err != nil || len(overlay.Points) != 2 || overlay.Effect != "" || overlay.Rotation != 42 {
		t.Fatalf("freehand path lost during save: %+v, %v", overlay, err)
	}

	legacy := url.Values{
		"kind": {"text"}, "start_seconds": {"0"}, "end_seconds": {"1"},
		"x_percent": {"10"}, "y_percent": {"10"}, "width_percent": {"10"}, "height_percent": {"10"},
		"rotation": {"0"}, "opacity_percent": {"100"}, "z": {"0"}, "font_size": {"12"}, "visible": {"true"},
	}
	overlay, err = overlayFromForm(legacy, 1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	if overlay.Effect != "" || overlay.Amount != 0 || overlay.Points != nil || overlay.Keyframes != nil {
		t.Fatalf("legacy form changed picture fields: %+v", overlay)
	}

	hidden := url.Values{
		"kind": {"text"}, "start_seconds": {"0"}, "end_seconds": {"1"},
		"x_percent": {"10"}, "y_percent": {"10"}, "width_percent": {"10"}, "height_percent": {"10"},
		"rotation": {"0"}, "opacity_percent": {"100"}, "z": {"0"}, "font_size": {"12"}, "visible": {"true"},
		"effect": {"blur"}, "amount": {"12"}, "keyframes": {"0.500000 40 50"}, "points": {"1,2\n3,4\n5,6"},
	}
	overlay, err = overlayFromForm(hidden, 1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	if overlay.Effect != "" || overlay.Amount != 0 || overlay.Points != nil || overlay.Keyframes != nil {
		t.Fatalf("text layer kept a hidden picture censor: %+v", overlay)
	}
	hidden.Set("keyframes", "unfinished")
	hidden.Set("points", "unfinished")
	hidden.Set("amount", "NaN")
	if _, err = overlayFromForm(hidden, 1920, 1080); err != nil {
		t.Fatalf("stale shape controls prevented saving text: %v", err)
	}
	hidden.Set("kind", "rectangle")
	hidden.Set("effect", "")
	if _, err = overlayFromForm(hidden, 1920, 1080); err != nil {
		t.Fatalf("stale controls prevented removing effect: %v", err)
	}
}
