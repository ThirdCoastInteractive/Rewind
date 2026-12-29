package encode

import (
	"strings"
	"testing"
)

func TestExportSpecQualityRejectsBadJSON(t *testing.T) {
	_, err := exportSpecQuality("export-1", []byte(`{"quality"`))
	if err == nil || !strings.Contains(err.Error(), "export-1") || !strings.Contains(err.Error(), "spec") {
		t.Fatalf("bad spec: %v", err)
	}
	got, err := exportSpecQuality("export-1", nil)
	if err != nil || got != "" {
		t.Fatalf("empty spec = %q %v", got, err)
	}
}
