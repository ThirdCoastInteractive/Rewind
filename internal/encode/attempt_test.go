package encode

import "testing"

func TestClassifyExportError(t *testing.T) {
	class, cap := classifyExportError("ffmpeg I/O error")
	if class != "transient" || cap != 3 {
		t.Fatalf("ffmpeg %s %d", class, cap)
	}
	class, cap = classifyExportError("worker died")
	if class != "transient" || cap != 3 {
		t.Fatalf("worker %s %d", class, cap)
	}
	class, cap = classifyExportError("something new from the encoder")
	if class != "transient" || cap != 3 {
		t.Fatalf("unknown %s %d", class, cap)
	}
	for _, msg := range []string{"missing source video", "invalid document", "censor audio failed"} {
		class, cap = classifyExportError(msg)
		if class != "deterministic" || cap != 1 {
			t.Fatalf("%q %s %d", msg, class, cap)
		}
	}
}
