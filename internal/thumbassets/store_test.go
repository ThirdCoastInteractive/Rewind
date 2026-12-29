package thumbassets

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "rewind-thumbnail-assets-test")
	if err != nil {
		panic(err)
	}
	os.Setenv(assetDirEnv, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestOpenBuiltins(t *testing.T) {
	for _, item := range catalog() {
		for _, pack := range []string{"", item.kind} {
			img, err := Open(item.kind, pack, item.key)
			if err != nil {
				t.Fatalf("Open(%s, %q, %s): %v", item.kind, pack, item.key, err)
			}
			if img.Bounds().Dx() == 0 || img.Bounds().Dy() == 0 {
				t.Fatalf("%s/%s empty bounds", item.kind, item.key)
			}
			drawn, err := render(item.kind, item.key)
			if err != nil {
				t.Fatal(err)
			}
			if !samePixels(img, drawn) {
				t.Fatalf("%s/%s does not match the renderer", item.kind, item.key)
			}
		}
	}
}

func TestPaperDiffersFromRedTabloid(t *testing.T) {
	paper, err := Open(kindTexture, "", "paper")
	if err != nil {
		t.Fatal(err)
	}
	red, err := Open(kindTexture, kindTexture, "red_tabloid")
	if err != nil {
		t.Fatal(err)
	}
	if paper.Bounds().Empty() || red.Bounds().Empty() {
		t.Fatal("empty bounds")
	}
	if samePixels(paper, red) || samePixels(sample64(paper), sample64(red)) {
		t.Fatal("paper and red_tabloid match")
	}
	if rowLuma(red, 64) >= rowLuma(red, 8) {
		t.Fatal("red_tabloid band is not darker")
	}
	news, err := Open(kindTexture, "", "newsroom")
	if err != nil {
		t.Fatal(err)
	}
	if rowLuma(news, 100) <= rowLuma(news, 8) {
		t.Fatal("newsroom bar is not lighter")
	}
	for _, key := range []string{"paper", "red_tabloid", "newsroom", "casino"} {
		img, err := Open(kindTexture, "", key)
		if err != nil {
			t.Fatal(err)
		}
		if flat(img) || !fullyOpaque(img) {
			t.Fatalf("%s is flat or transparent", key)
		}
	}
}

func TestArrowAlpha(t *testing.T) {
	for _, key := range []string{"right", "down"} {
		img, err := Open(kindArrow, "", key)
		if err != nil {
			t.Fatal(err)
		}
		b := img.Bounds()
		if alphaOf(img, b.Min.X, b.Min.Y) != 0 {
			t.Fatalf("%s corner is opaque", key)
		}
		if !hasOpaque(img) {
			t.Fatalf("%s has no opaque pixel", key)
		}
		small := sample64(img)
		if alphaOf(small, 0, 0) != 0 || !hasOpaque(small) {
			t.Fatalf("%s is not distinguishable at 64px", key)
		}
	}
}

func TestListBuiltins(t *testing.T) {
	got := map[string]Item{}
	for _, item := range List() {
		got[item.Kind+"/"+item.Pack+"/"+item.Key] = item
	}
	for _, item := range catalog() {
		found, ok := got[item.kind+"/"+item.kind+"/"+item.key]
		if !ok || found.Path == "" {
			t.Fatalf("missing %s/%s", item.kind, item.key)
		}
	}
	if _, err := Open(kindTexture, "other", "paper"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("foreign pack err = %v", err)
	}
}

func TestSaveUploadRejects(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(assetDirEnv, dir)
	pngBytes := mustPNG(t, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	cases := []struct {
		kind string
		pack string
		key  string
		data []byte
		mime string
	}{
		{kind: "..", pack: kindTexture, key: "paper", data: pngBytes, mime: "image/png"},
		{kind: kindTexture, pack: "..", key: "paper", data: pngBytes, mime: "image/png"},
		{kind: kindTexture, pack: kindTexture, key: "..", data: pngBytes, mime: "image/png"},
		{kind: kindTexture, pack: "a/b", key: "paper", data: pngBytes, mime: "image/png"},
		{kind: kindTexture, pack: kindTexture, key: `a\b`, data: pngBytes, mime: "image/png"},
		{kind: "tex/ture", pack: kindTexture, key: "paper", data: pngBytes, mime: "image/png"},
		{kind: kindTexture, pack: `a\b`, key: "paper", data: pngBytes, mime: "image/png"},
		{kind: kindTexture, pack: "foo..bar", key: "paper", data: pngBytes, mime: "image/png"},
		{kind: "", pack: kindTexture, key: "paper", data: pngBytes, mime: "image/png"},
		{kind: kindTexture, pack: kindTexture, key: "", data: pngBytes, mime: "image/png"},
		{kind: kindSticker, pack: "", key: "x", data: []byte("not-an-image"), mime: "image/png"},
		{kind: kindSticker, pack: "", key: "x", data: bytes.Repeat([]byte{0}, MaxUploadBytes+1), mime: "image/png"},
		{kind: kindSticker, pack: "", key: "x", data: pngBytes, mime: "text/plain"},
	}
	for _, tc := range cases {
		_, err := SaveUpload(tc.kind, tc.pack, tc.key, tc.data, tc.mime)
		if !errors.Is(err, ErrRejected) {
			t.Fatalf("SaveUpload(%q, %q, %q) err = %v", tc.kind, tc.pack, tc.key, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("rejected upload wrote %d entries", len(entries))
	}
}

func TestSaveUploadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(assetDirEnv, dir)
	want := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	want.SetNRGBA(1, 1, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, want); err != nil {
		t.Fatal(err)
	}
	path, err := SaveUpload(kindSticker, "", "round", buf.Bytes(), "image/png; charset=binary")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "round.png" {
		t.Fatalf("path = %s", path)
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil || stringsHasDotDot(rel) {
		t.Fatalf("path %s escaped %s", path, dir)
	}
	for _, pack := range []string{"", kindSticker} {
		got, err := Open(kindSticker, pack, "round")
		if err != nil {
			t.Fatalf("pack %q: %v", pack, err)
		}
		if !samePixels(want, got) {
			t.Fatalf("pack %q pixels differ", pack)
		}
	}
	found := false
	for _, item := range List() {
		if item.Kind == kindSticker && item.Key == "round" && item.Path == path {
			found = true
		}
	}
	if !found {
		t.Fatal("upload missing from List")
	}
}

func TestSaveUploadJPEG(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(assetDirEnv, dir)
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	path, err := SaveUpload("logo", "", "mark", buf.Bytes(), "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(path) != extJPG {
		t.Fatalf("path = %s", path)
	}
	got, err := Open("logo", "logo", "mark")
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds().Dx() != 2 || got.Bounds().Dy() != 2 {
		t.Fatalf("bounds = %v", got.Bounds())
	}
}

func TestRewritePacks(t *testing.T) {
	if os.Getenv("REWRITE_THUMB_PACKS") != "1" {
		t.Skip()
	}
	if err := writeBuiltins("packs"); err != nil {
		t.Fatal(err)
	}
}

func mustPNG(t *testing.T, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	img.SetNRGBA(1, 1, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func stringsHasDotDot(rel string) bool {
	return rel == ".." || len(rel) >= 3 && rel[:3] == ".."+string(os.PathSeparator)
}

func sample64(src image.Image) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			sx := b.Min.X + x*b.Dx()/64
			sy := b.Min.Y + y*b.Dy()/64
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}

func rowLuma(img image.Image, y int) int {
	b := img.Bounds()
	sum := 0
	for x := b.Min.X; x < b.Max.X; x++ {
		r, g, bv, _ := img.At(x, b.Min.Y+y).RGBA()
		sum += int((r + g + bv) / 3)
	}
	return sum / b.Dx()
}

func samePixels(a, b image.Image) bool {
	ab, bb := a.Bounds(), b.Bounds()
	if ab.Dx() != bb.Dx() || ab.Dy() != bb.Dy() {
		return false
	}
	for y := 0; y < ab.Dy(); y++ {
		for x := 0; x < ab.Dx(); x++ {
			ar, ag, abv, aa := a.At(ab.Min.X+x, ab.Min.Y+y).RGBA()
			br, bg, bbv, ba := b.At(bb.Min.X+x, bb.Min.Y+y).RGBA()
			if ar != br || ag != bg || abv != bbv || aa != ba {
				return false
			}
		}
	}
	return true
}

func alphaOf(img image.Image, x, y int) uint32 {
	_, _, _, a := img.At(x, y).RGBA()
	return a
}

func fullyOpaque(img image.Image) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if alphaOf(img, x, y) == 0 {
				return false
			}
		}
	}
	return true
}

func hasOpaque(img image.Image) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if alphaOf(img, x, y) == 0xffff {
				return true
			}
		}
	}
	return false
}

func flat(img image.Image) bool {
	b := img.Bounds()
	r0, g0, b0, a0 := img.At(b.Min.X, b.Min.Y).RGBA()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bv, a := img.At(x, y).RGBA()
			if r != r0 || g != g0 || bv != b0 || a != a0 {
				return false
			}
		}
	}
	return true
}
