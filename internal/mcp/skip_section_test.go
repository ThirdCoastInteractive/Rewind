package mcp

import (
	"strings"
	"testing"
)

func TestSkipSectionRejectsBadTimesBeforeWrite(t *testing.T) {
	ctx := dryRunWriteCtx()
	_, _, err := skipSection(nil)(ctx, nil, &skipSectionArgs{VideoID: dryRunVideoID, Start: "nope", End: "32:15", DryRun: true})
	if err == nil || !strings.Contains(err.Error(), "invalid time") {
		t.Fatalf("start: %v", err)
	}
	_, _, err = skipSection(nil)(ctx, nil, &skipSectionArgs{VideoID: dryRunVideoID, Start: "32:15", End: "1:00", DryRun: true})
	if err == nil || !strings.Contains(err.Error(), "end time") {
		t.Fatalf("order: %v", err)
	}
}

func TestSkipSectionDryRunNeedsDatabase(t *testing.T) {
	ctx := dryRunWriteCtx()
	_, _, err := skipSection(nil)(ctx, nil, &skipSectionArgs{VideoID: dryRunVideoID, Start: "0:00", End: "32:15", Trim: true, DryRun: true})
	if err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("dry_run: %v", err)
	}
}

func TestListSkipSectionsRequiresAuth(t *testing.T) {
	_, _, err := listSkipSections(nil)(t.Context(), nil, &listSkipSectionsArgs{VideoID: dryRunVideoID})
	if err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("list: %v", err)
	}
}
