package poster

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testFrames struct{ img image.Image }

func (f testFrames) Grab(context.Context, string, float64, int) (image.Image, error) {
	return f.img, nil
}
func (f testFrames) Faces(context.Context, string, float64) ([]Face, error) { return nil, nil }

func TestParseAllLegacySpecs(t *testing.T) {
	files, err := filepath.Glob("testdata/specs_yc/**/*.json")
	if err != nil {
		t.Fatal(err)
	}
	// filepath.Glob does not recurse on Windows; walk the preserved fixtures.
	files = nil
	err = filepath.WalkDir("testdata/specs_yc", func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.IsDir() && strings.HasSuffix(path, ".json") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 38 {
		t.Fatalf("expected all 38 source specs preserved, got %d", len(files))
	}
	manifest, e := os.ReadFile("testdata/specs_yc.sha256")
	if e != nil {
		t.Fatal(e)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(manifest)), "\n") {
		parts := strings.Fields(line)
		if len(parts) != 2 {
			t.Fatalf("bad hash line %q", line)
		}
		raw, e := os.ReadFile(filepath.Join("testdata/specs_yc", filepath.FromSlash(parts[1])))
		if e != nil {
			t.Fatal(e)
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != parts[0] {
			t.Errorf("fixture changed: %s", parts[1])
		}
	}
	unsupported := 0
	for _, path := range files {
		raw, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		s, e := ParseSpec(raw)
		if e != nil {
			if strings.Contains(e.Error(), "blur is not allowed") || strings.Contains(e.Error(), "at most 3 frame layers") {
				unsupported++
				continue
			}
			t.Errorf("%s: %v", path, e)
			continue
		}
		if e = ValidateSpec(s); e != nil {
			t.Errorf("%s validation: %v", path, e)
		}
	}
	if unsupported == 0 {
		t.Fatal("expected legacy specs requiring explicit repair/conversion")
	}
}

func TestExplicitlyConvertedLegacyFixturesRender(t *testing.T) {
	files := []string{}
	err := filepath.WalkDir("testdata/specs_yc", func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.IsDir() && strings.HasSuffix(path, ".json") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 38 {
		t.Fatalf("expected 38 preserved fixtures, got %d", len(files))
	}
	frameFile, e := os.Open("testdata/frame-f0.jpg")
	if e != nil {
		t.Fatal(e)
	}
	frame, e := jpeg.Decode(frameFile)
	_ = frameFile.Close()
	if e != nil {
		t.Fatal(e)
	}
	provider := testFrames{img: frame}
	for _, path := range files {
		raw, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		var before Spec
		if e = json.Unmarshal(raw, &before); e != nil {
			t.Errorf("%s unmarshal: %v", path, e)
			continue
		}
		byT := map[float64]string{}
		for _, l := range before.Layers {
			if l.Type == "frame" {
				byT[l.T] = "fixture-video"
			}
		}
		s, e := ConvertLegacySpec(raw, byT)
		if e != nil {
			t.Errorf("%s explicit conversion: %v", path, e)
			continue
		}
		if len(s.Size) != 2 {
			s.Size = []int{1280, 720}
		}
		if s.Size[0] == 1080 && s.Size[1] == 1920 {
			s, e = RepairSafeZone(s, nil)
			if e != nil {
				t.Errorf("%s explicit safe-zone repair: %v", path, e)
				continue
			}
		}
		r, e := RenderSpec(context.Background(), s, provider, false)
		if e != nil {
			var renderErr *RenderError
			if filepath.ToSlash(path) == "testdata/specs_yc/longform/2_4ad421a2_v1_shorts_died.json" && errors.As(e, &renderErr) && strings.Contains(strings.Join(renderErr.SafeZone.Problems, " "), "canvas right by") {
				continue // This preserved legacy fixture has actual ink beyond the output canvas.
			}
			t.Errorf("%s render: %v", path, e)
			continue
		}
		cfg, e := jpeg.DecodeConfig(bytes.NewReader(r.JPEG))
		if e != nil || cfg.Width != s.Size[0] || cfg.Height != s.Size[1] {
			t.Errorf("%s output %dx%d: %v", path, cfg.Width, cfg.Height, e)
		}
	}
}

func TestSpecRejectsBlurAndExcessFrames(t *testing.T) {
	base := Spec{Size: []int{1280, 720}, Layers: []Layer{{Type: "bgblur"}}}
	if err := ValidateSpec(base); err == nil || !strings.Contains(err.Error(), "blur is not allowed") {
		t.Fatalf("expected blur rejection, got %v", err)
	}
	base.Layers = []Layer{{Type: "frame", Box: []float64{0, 0, 1, 1}}, {Type: "frame", Box: []float64{0, 0, 1, 1}}, {Type: "frame", Box: []float64{0, 0, 1, 1}}, {Type: "frame", Box: []float64{0, 0, 1, 1}}}
	if err := ValidateSpec(base); err == nil {
		t.Fatal("fourth frame was accepted")
	}
}

func TestRepairAndExplicitLegacyConversion(t *testing.T) {
	raw := []byte(`{"layers":[{"type":"bgblur","t":1}]}`)
	if _, err := ParseSpec(raw); err == nil {
		t.Fatal("implicit bgblur conversion accepted")
	}
	s, err := ConvertLegacySpec(raw, map[float64]string{1: "video-a"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Layers[0].Type != "frame" || s.Layers[0].Video != "video-a" {
		t.Fatalf("conversion did not explicitly repair frame: %+v", s.Layers[0])
	}
	if _, err = ConvertLegacySpec(raw, nil); err == nil {
		t.Fatal("missing source mapping guessed")
	}
}

func TestLayerRenderExactJPEG(t *testing.T) {
	f, err := os.Open("testdata/frame-f0.jpg")
	if err != nil {
		t.Fatal(err)
	}
	im, err := jpeg.Decode(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	s := Spec{Style: "kino", Size: []int{1280, 720}, Layers: []Layer{{Type: "frame", Video: "fixture", T: 1, Box: []float64{0, 0, 1280, 720}}}}
	r, err := RenderSpec(context.Background(), s, testFrames{img: im}, false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Width != 1280 || r.Height != 720 {
		t.Fatalf("dimensions %dx%d", r.Width, r.Height)
	}
	if len(r.JPEG) < 3 || r.JPEG[0] != 0xff || r.JPEG[1] != 0xd8 || len(r.JPEG) >= 2_000_000 {
		t.Fatalf("invalid/oversize jpeg: %d bytes", len(r.JPEG))
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(r.JPEG))
	if err != nil || cfg.Width != 1280 || cfg.Height != 720 {
		t.Fatalf("decode config %+v %v", cfg, err)
	}
	preview, err := RenderSpecPreview(context.Background(), s, testFrames{img: im}, 480)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = jpeg.DecodeConfig(bytes.NewReader(preview.JPEG))
	if err != nil || cfg.Width != 480 || cfg.Height != 270 || preview.Width != cfg.Width || preview.Height != cfg.Height {
		t.Fatalf("preview dimensions %dx%d, JPEG %+v: %v", preview.Width, preview.Height, cfg, err)
	}
}

func TestSafeZoneRules(t *testing.T) {
	s := Spec{Size: []int{1080, 1920}, Layers: []Layer{{Type: "text", Words: []Word{{ptrString("NO"), nil}}, XY: []float64{960, 100}, Size: 200}}}
	z := CheckSafeZone(s, []Face{{X: 970, Y: 500, W: 80, H: 80}})
	if z.OK || !strings.Contains(strings.Join(z.Problems, " "), "text layer 0") || !strings.Contains(strings.Join(z.Problems, " "), "face out") {
		t.Fatalf("expected safe-zone failures: %+v", z)
	}
	s.Layers = []Layer{{Type: "frame", Box: []float64{700, 300, 200, 250}, Border: "#fff", BorderW: 10}, {Type: "text", Words: []Word{{ptrString("NO"), nil}}, XY: []float64{500, 900}, Size: 100}}
	z = CheckSafeZone(s, []Face{{X: 750, Y: 400, W: 80, H: 80}})
	if !z.OK {
		t.Fatalf("face inside host box should be allowed: %+v", z)
	}
}

type faceErrProvider struct {
	img   image.Image
	faces []Face
	err   error
}

func (p faceErrProvider) Grab(context.Context, string, float64, int) (image.Image, error) {
	return p.img, nil
}
func (p faceErrProvider) Faces(context.Context, string, float64) ([]Face, error) {
	if p.err != nil {
		return nil, p.err
	}
	return p.faces, nil
}

func TestSafeZoneFailsWhenFaceDetectionIsDown(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	down := faceErrProvider{img: img, err: errors.New("face detection unavailable")}
	inZone := Spec{Style: "kino", Size: []int{1080, 1920}, Layers: []Layer{
		{Type: "frame", Video: "v", Box: []float64{0, 0, 1080, 1920}},
		{Type: "text", Words: []Word{{ptrString("NO"), nil}}, XY: []float64{500, 900}, Size: 100},
	}}
	_, err := RenderSpec(context.Background(), inZone, down, false)
	var re *RenderError
	if !errors.As(err, &re) || re.SafeZone.OK || !strings.Contains(strings.Join(re.SafeZone.Problems, " "), "face detection unavailable for v") {
		t.Fatalf("downtime reported OK: %v", err)
	}

	out := inZone
	out.Layers = []Layer{
		{Type: "frame", Video: "v", Box: []float64{0, 0, 1080, 1920}},
		{Type: "text", Words: []Word{{ptrString("NO"), nil}}, XY: []float64{700, 100}, Size: 200},
	}
	_, err = RenderSpec(context.Background(), out, down, false)
	if !errors.As(err, &re) || re.SafeZone.OK || !strings.Contains(strings.Join(re.SafeZone.Problems, " "), "safe-zone top") {
		t.Fatalf("text outside the portrait safe zone must fail by edge: %v", err)
	}

	faceOut := inZone
	faceOut.Layers = []Layer{
		{Type: "frame", Video: "v", Fit: "contain", Box: []float64{0, 0, 1080, 1920}},
		{Type: "text", Words: []Word{{ptrString("NO"), nil}}, XY: []float64{500, 900}, Size: 100},
	}
	_, err = RenderSpec(context.Background(), faceOut, faceErrProvider{img: img, faces: []Face{{X: 1700, Y: 100, W: 120, H: 120}}}, false)
	if !errors.As(err, &re) || !strings.Contains(strings.Join(re.SafeZone.Problems, " "), "face out") {
		t.Fatalf("a returned face outside the zone must still fail: %v", err)
	}

	crop := Spec{Style: "kino", Size: []int{1080, 1920}, Layers: []Layer{{Type: "frame", Video: "v", Box: []float64{0, 0, 1080, 1920}, CropFocus: "face"}}}
	_, err = RenderSpec(context.Background(), crop, down, false)
	var cropZone *RenderError
	if err == nil || !strings.Contains(err.Error(), "face detection unavailable") || errors.As(err, &cropZone) {
		t.Fatalf("crop_focus face must still error when detection is down, got %v", err)
	}
}

func TestStyleAcceptsStackedOutlineAndOverride(t *testing.T) {
	var s Style
	if err := json.Unmarshal([]byte(`{"font":"Anton","size":120,"fill":"#fff","outline":[["#000",20],["#f00",6]],"shadow":{"offset":[3,4],"blur":10,"opacity":200},"glow":{"radius":20}}`), &s); err != nil {
		t.Fatal(err)
	}
	if len(s.OutlineStack) != 2 || s.Font != "Anton" || s.FontSize == nil || *s.Shadow.Blur != 10 || s.Glow != nil {
		t.Fatalf("unexpected normalized thumbnail style: %+v", s)
	}
}

func TestSourceFaceTransformsThroughCropAndCover(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	mapped, ok := mapFaceToOutput(Layer{Box: []float64{0, 0, 1080, 800}, Crop: []float64{1000, 0, 1800, 900}, Focus: []float64{.5, .5}}, Face{X: 1200, Y: 400, W: 100, H: 100}, src)
	if !ok {
		t.Fatal("face should intersect frame crop")
	}
	if mapped.X < 269 || mapped.X > 271 || mapped.Y < 331 || mapped.Y > 334 || mapped.W < 134 || mapped.W > 136 {
		t.Fatalf("unexpected output face %+v", mapped)
	}
	box, ok := ResolveFaceBox(Layer{Box: []float64{0, 0, 1080, 800}, Crop: []float64{1000, 0, 1800, 900}, Focus: []float64{.5, .5}}, Face{X: 1200, Y: 400, W: 100, H: 100}, src)
	if !ok || box.W != mapped.W || box.X != mapped.X {
		t.Fatalf("face box helper %+v %v", box, ok)
	}
}

func TestHardOutlineAndTextMaxWidth(t *testing.T) {
	mask := image.NewAlpha(image.Rect(0, 0, 15, 15))
	mask.SetAlpha(7, 7, color.Alpha{A: 255})
	grown := dilateMask(mask, 3)
	if grown.AlphaAt(4, 7).A != 255 || grown.AlphaAt(3, 7).A != 0 || grown.AlphaAt(4, 4).A != 255 {
		t.Fatal("outline dilation is not a hard Chebyshev edge")
	}
	style, ok := BuiltinStyle("kino")
	if !ok {
		t.Fatal("missing kino style")
	}
	words := []string{"THIS", "IS", "A", "LONG", "THUMBNAIL", "TITLE"}
	fitTextSize(words, &style, 250)
	img, e := renderLayerText(words, nil, style)
	if e != nil {
		t.Fatal(e)
	}
	if img.Bounds().Dx() > 250 {
		t.Fatalf("fitted text width %d > 250", img.Bounds().Dx())
	}
	if e = ValidateSpec(Spec{Size: []int{1280, 720}, Override: Style{FontSize: ptrFloat(1e9)}}); e == nil {
		t.Fatal("unbounded override font size accepted")
	}
}

func TestJPEGExactSizesAndQualityStepdown(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for i := 0; i < len(source.Pix); i += 4 {
		source.Pix[i] = 70
		source.Pix[i+1] = 120
		source.Pix[i+2] = 180
		source.Pix[i+3] = 255
	}
	provider := testFrames{img: source}
	for _, size := range [][]int{{1280, 720}, {1920, 1080}, {1080, 1920}} {
		s := Spec{Size: size, Layers: []Layer{{Type: "frame", Video: "v", Box: []float64{0, 0, float64(size[0]), float64(size[1])}}}}
		r, e := RenderSpec(context.Background(), s, provider, false)
		if e != nil {
			t.Fatal(e)
		}
		cfg, e := jpeg.DecodeConfig(bytes.NewReader(r.JPEG))
		if e != nil || cfg.Width != size[0] || cfg.Height != size[1] {
			t.Fatalf("size %v: %+v %v", size, cfg, e)
		}
		if len(r.JPEG) >= 2_000_000 || r.Quality != 90 {
			t.Fatalf("quality policy: bytes=%d quality=%d", len(r.JPEG), r.Quality)
		}
	}
	noise := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	state := uint32(1)
	for i := 0; i < len(noise.Pix); i += 4 {
		state = state*1664525 + 1013904223
		noise.Pix[i] = byte(state >> 24)
		state = state*1664525 + 1013904223
		noise.Pix[i+1] = byte(state >> 24)
		state = state*1664525 + 1013904223
		noise.Pix[i+2] = byte(state >> 24)
		noise.Pix[i+3] = 255
	}
	data, q, e := EncodeJPEG(noise, 75)
	if e != nil {
		t.Fatal(e)
	}
	if q != 90 && q != 85 && q != 80 && q != 75 && q != 70 {
		t.Fatalf("unexpected quality %d", q)
	}
	if len(data) >= 2_000_000 {
		t.Fatalf("noise JPEG is %d bytes", len(data))
	}
}

func TestBuiltInLayoutAnchorsAndLayerOrder(t *testing.T) {
	lines := [][]Word{{{ptrString("TOP"), nil}}, {{ptrString("SECOND"), nil}}}
	split, e := BuiltinLayout("split", []int{1280, 720}, "kino", "v", 1, 2, lines)
	if e != nil {
		t.Fatal(e)
	}
	if len(split.Layers) < 4 {
		t.Fatalf("missing split layers %+v", split.Layers)
	}
	g := GeometryForLayout("split", 1280, 720)
	right, e := ResolveAnchor(Placement{Anchor: "right_panel"}, Box{}, g)
	if e != nil || right != (Box{640, 0, 640, 720}) {
		t.Fatalf("right panel %+v %v", right, e)
	}
	right, e = ResolveAnchor(Placement{Anchor: "right_panel"}, Box{0, 0, 100, 100}, g)
	if e != nil || right != (Box{640, 0, 640, 720}) {
		t.Fatalf("bare resized right_panel %+v %v", right, e)
	}
	if _, e = ResolveAnchor(Placement{Anchor: "right_panel", Scale: .01}, Box{}, g); e == nil {
		t.Fatal("placement scale below .1 accepted")
	}
	if _, e = ResolveAnchor(Placement{Anchor: "right_panel", Align: "diagonal"}, Box{}, g); e == nil {
		t.Fatal("invalid alignment accepted")
	}
	short, e := BuiltinLayout("stack916", []int{1080, 1920}, "kino", "v", 1, 2, lines)
	if e != nil {
		t.Fatal(e)
	}
	if short.Override.Rotation == nil || *short.Override.Rotation != 0 || !short.Override.DisableGradient {
		t.Fatalf("short preset override %+v", short.Override)
	}
	s := Spec{Size: []int{1280, 720}, Layers: []Layer{{Type: "bar", Box: []float64{0, 0, 100, 100}, Color: "#ff0000"}, {Type: "bar", Box: []float64{0, 0, 40, 40}, Color: "#00ff00"}}}
	r, e := RenderSpec(context.Background(), s, nil, false)
	if e != nil {
		t.Fatal(e)
	}
	decoded, e := jpeg.Decode(bytes.NewReader(r.JPEG))
	if e != nil {
		t.Fatal(e)
	}
	rr, gg, _, _ := decoded.At(20, 20).RGBA()
	if gg <= rr {
		t.Fatalf("later layer did not cover earlier: %d %d", rr, gg)
	}
}

func TestStyleJSONRoundTripAndNullOverrides(t *testing.T) {
	raw := []byte(`{"font":"Anton","size":150,"fill":"#fff","fill2":"#ffd400","gradient":["#fff","#f90"],"outline":[["#000",20],["#f00",6]],"shadow":{"color":"#000","offset":[8,10],"opacity":200}}`)
	var style Style
	if e := json.Unmarshal(raw, &style); e != nil {
		t.Fatal(e)
	}
	encoded, e := json.Marshal(style)
	if e != nil {
		t.Fatal(e)
	}
	var again Style
	if e = json.Unmarshal(encoded, &again); e != nil {
		t.Fatal(e)
	}
	if len(again.OutlineStack) != 2 || again.Fill2 == nil || again.Shadow == nil || len(again.Gradient) != 2 {
		t.Fatalf("roundtrip lost preset fields: %s", encoded)
	}
	var clear Style
	if e = json.Unmarshal([]byte(`{"gradient":null,"shadow":null,"glow":null,"fill":null,"fill2":null,"accent":null,"outline":null,"highlight_box":null}`), &clear); e != nil {
		t.Fatal(e)
	}
	merged := MergeStyles(style, clear)
	if len(merged.Gradient) != 0 || merged.Shadow != nil || merged.Glow != nil || merged.Fill != nil || merged.Fill2 != nil || merged.Accent != nil || len(merged.OutlineStack) != 0 || merged.HighlightBox != nil {
		t.Fatalf("explicit null failed to clear inherited style: %+v", merged)
	}
	if _, e = json.Marshal(clear); e != nil {
		t.Fatal(e)
	}
	if _, e = ParseStyle([]byte(`{"outline":17}`)); e == nil {
		t.Fatal("invalid style type accepted")
	}
	jer, ok := BuiltinStyle("kino.jer")
	if !ok || len(jer.OutlineStack) != 2 || jer.Accent == nil || *jer.Accent != "#FFB000" || jer.Fill2 == nil || *jer.Fill2 != "#FFFFFF" {
		t.Fatalf("built-in inheritance: %+v", jer)
	}
	if _, ok = BuiltinStyle("not-a-preset"); ok {
		t.Fatal("unknown style reported as built-in")
	}
}

func ptrString(s string) *string { return &s }

var _ color.Color = color.NRGBA{}
