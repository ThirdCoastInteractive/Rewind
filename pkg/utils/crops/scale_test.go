package crops

import "testing"

func TestSplitCropVariant(t *testing.T) {
	id, scale, ok := SplitCropVariant("crop:d52fd79d-07cb-4c5b-b77d-6b3ae9b8ee06@frame")
	if !ok || id != "d52fd79d-07cb-4c5b-b77d-6b3ae9b8ee06" || scale != "frame" {
		t.Fatalf("split = %q %q %v", id, scale, ok)
	}
	id, scale, ok = SplitCropVariant("crop:abc")
	if !ok || id != "abc" || scale != "1" {
		t.Fatalf("plain = %q %q %v", id, scale, ok)
	}
	if _, _, ok := SplitCropVariant("full"); ok {
		t.Fatal("full frame is not a crop variant")
	}
}

func TestScaledExportSizeFrameFillsSource(t *testing.T) {
	crop := Crop{Width: 0.1807044410413476, Height: 0.1807044410413476}
	w, h, apply, err := ScaledExportSize(1920, 1080, crop, "frame")
	if err != nil || !apply || w != 1920 || h != 1080 {
		t.Fatalf("frame = %d×%d apply=%v err=%v", w, h, apply, err)
	}
	w, h, apply, err = ScaledExportSize(1920, 1080, crop, "2")
	if err != nil || !apply || w != 694 || h != 390 {
		t.Fatalf("2× = %d×%d apply=%v err=%v", w, h, apply, err)
	}
	w, h, apply, err = ScaledExportSize(1920, 1080, crop, "1")
	if err != nil || apply {
		t.Fatalf("native should not scale: %d×%d %v", w, h, err)
	}
}

func TestScaledExportSizeCapsLongSide(t *testing.T) {
	crop := Crop{Width: 1, Height: 1}
	w, h, apply, err := ScaledExportSize(1920, 1080, crop, "4")
	if err != nil || !apply || w != 3840 || h != 2160 {
		t.Fatalf("cap = %d×%d apply=%v err=%v", w, h, apply, err)
	}
}
