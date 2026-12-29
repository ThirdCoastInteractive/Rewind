package wiki

import "strings"
import "testing"

func TestDeleteSummary(t *testing.T) {
	if got := DeleteSummary("  "); got != "Deleted" {
		t.Fatalf("blank: %q", got)
	}
	if got := DeleteSummary(" duplicate \n page "); got != "Deleted: duplicate page" {
		t.Fatalf("reason: %q", got)
	}
	long := strings.Repeat("a", 300)
	got := DeleteSummary(long)
	if !strings.HasPrefix(got, "Deleted: ") || len(got) != len("Deleted: ")+240 {
		t.Fatalf("len=%d %q", len(got), got[:20])
	}
}
