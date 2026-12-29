package content

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/mcp"
)

func TestCensorReexportNoticeKeepsPartialReceipts(t *testing.T) {
	toast, problem := censorReexportNotice(false, []mcp.CensorReexportItem{
		{ProjectID: "a", ExportID: "job-1"},
		{ProjectID: "b", Error: "video unavailable"},
		{ProjectID: "c", ExportID: "job-2"},
	})
	if toast != "Queued 2 censor re-exports." || !strings.Contains(problem, "1 project was not queued") || !strings.Contains(problem, "video unavailable") {
		t.Fatalf("toast=%q problem=%q", toast, problem)
	}
	toast, problem = censorReexportNotice(true, []mcp.CensorReexportItem{{ProjectID: "a"}})
	if toast != "Dry run: 1 censor re-export." || problem != "" {
		t.Fatalf("dry toast=%q problem=%q", toast, problem)
	}
}
