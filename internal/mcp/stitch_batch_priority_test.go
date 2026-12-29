package mcp

import (
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestStitchBatchPriorityDescriptions(t *testing.T) {
	const sentence = "Lower number renders first"
	if !strings.Contains(stitchExportBatchDescription, sentence) {
		t.Fatalf("stitchExportBatchDescription %q", stitchExportBatchDescription)
	}
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerStitchBatchTools(srv, nil)
	names := listedToolDescriptions(t, srv)
	for _, name := range []string{"stitch_export_batch", "batch_export"} {
		desc, ok := names[name]
		if !ok {
			t.Fatalf("missing %s", name)
		}
		if !strings.Contains(desc, sentence) {
			t.Fatalf("%s description %q", name, desc)
		}
	}
}
