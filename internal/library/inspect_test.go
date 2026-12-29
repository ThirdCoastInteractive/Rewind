package library

import (
	"image"
	"image/color"
	"testing"
	"time"
)

func TestOpaqueBackgroundRejectsWhiteAndCheckerboard(t *testing.T) {
	white := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			white.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
		}
	}
	if !OpaqueBackground(white) {
		t.Fatal("solid white margin must be refused")
	}
	board := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			c := color.RGBA{200, 200, 200, 255}
			if (x+y)%2 == 0 {
				c = color.RGBA{100, 100, 100, 255}
			}
			board.SetRGBA(x, y, c)
		}
	}
	if !OpaqueBackground(board) {
		t.Fatal("checkerboard margin must be refused")
	}
}

func TestKeyGreenClearsTheField(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			src.SetRGBA(x, y, color.RGBA{0, 255, 0, 255})
		}
	}
	src.SetRGBA(1, 1, color.RGBA{180, 20, 20, 255})
	out := KeyGreen(src)
	if _, _, _, a := out.At(0, 0).RGBA(); a != 0 {
		t.Fatal("green field stayed opaque")
	}
	if _, _, _, a := out.At(1, 1).RGBA(); a == 0 {
		t.Fatal("subject pixel was keyed")
	}
	if OpaqueBackground(out) {
		t.Fatal("keyed chip still looks like an opaque background")
	}
}

func TestPrivateImportURLsAreRefused(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1/chip.png",
		"http://10.0.0.1/chip.png",
		"http://169.254.1.1/chip.png",
		"http://localhost/chip.png",
		"file:///etc/passwd",
	} {
		if err := ValidateImportURL(raw); err == nil {
			t.Fatalf("%s was accepted", raw)
		}
	}
}

func TestUploadRejectsAPathAndAMismatch(t *testing.T) {
	if err := RejectPathPayload([]byte(`{"path":"/tmp/chip.png"}`)); err != ErrUploadPath {
		t.Fatalf("path err=%v", err)
	}
	if err := RejectPathPayload([]byte{0x89, 'P', 'N', 'G'}); err != nil {
		t.Fatal(err)
	}
	reuse, err := FinalizeState("complete", time.Now().Add(-time.Hour), time.Now(), "abc", "abc")
	if err != nil || !reuse {
		t.Fatalf("reuse=%v err=%v", reuse, err)
	}
	if _, err = FinalizeState("complete", time.Now().Add(time.Hour), time.Now(), "abc", "def"); err != ErrUploadConflict {
		t.Fatalf("mismatch err=%v", err)
	}
	if _, err = FinalizeState("open", time.Now().Add(-time.Minute), time.Now(), "", "abc"); err != ErrUploadExpired {
		t.Fatalf("expired err=%v", err)
	}
}
