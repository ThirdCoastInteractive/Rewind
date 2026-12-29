package templates

import "testing"

func TestVisionOptionLabelDropsOperators(t *testing.T) {
	if visionOptionLabel("$in") != "" || visionOptionLabel("  $in ") != "" {
		t.Fatal("operator label")
	}
	if visionOptionLabel("The Quartering") != "The Quartering" {
		t.Fatal("channel")
	}
	if visionOptionLabel("Dungeons &amp; Dragons") != "Dungeons & Dragons" {
		t.Fatal("entity")
	}
}
