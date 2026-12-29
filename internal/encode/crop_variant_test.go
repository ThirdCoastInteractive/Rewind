package encode

import "testing"

func TestCropIDFromVariantIgnoresScaleAndCensor(t *testing.T) {
	id := "d52fd79d-07cb-4c5b-b77d-6b3ae9b8ee06"
	got := cropIDFromVariant("crop:" + id + "@frame~c0123abcd")
	if got != id {
		t.Fatalf("crop id = %q", got)
	}
	if cropIDFromVariant("full") != "" {
		t.Fatal("full frame has no crop id")
	}
}
