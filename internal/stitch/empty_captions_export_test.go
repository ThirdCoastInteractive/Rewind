package stitch

import "testing"

func TestExportEmptyBurnReusesCaptionlessRender(t *testing.T) {
	opts := RenderOptions{Format: "mp4", CaptionMode: "burn"}
	none := opts
	none.CaptionMode = "none"
	if renderRequestHash(4, "export", effectiveExportCaptions(opts, Document{}, "export")) != renderRequestHash(4, "export", none) {
		t.Fatal("duplicate export for empty captions")
	}
	if effectiveExportCaptions(opts, Document{Captions: []Caption{{Text: "caption"}}}, "export").CaptionMode != "burn" || effectiveExportCaptions(opts, Document{}, "preview").CaptionMode != "burn" {
		t.Fatal("changed visible captions or a preview")
	}
}
