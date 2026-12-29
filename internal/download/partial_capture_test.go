package download

import "testing"

func TestAbandonPartialCapture(t *testing.T) {
	if !abandonPartialCapture(7094, 7094, true, true) {
		t.Fatal("video with no audio was kept")
	}
	if !abandonPartialCapture(6506, 1870, false, false) {
		t.Fatal("short prefix of a known source was kept")
	}
	if abandonPartialCapture(200, 100, true, false) {
		t.Fatal("prefix within two minutes was abandoned")
	}
	if abandonPartialCapture(0, 10, false, false) {
		t.Fatal("unknown duration and unknown audio was abandoned")
	}
	if abandonPartialCapture(30, 30, true, false) {
		t.Fatal("complete short file was abandoned")
	}
}
