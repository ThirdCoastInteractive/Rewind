package encode

import (
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestStitchRejectsBadGlobalFiltersAndDocument(t *testing.T) {
	err := processStitchBody(context.Background(), nil, t.TempDir(), t.TempDir(), &db.FindAndLockPendingStitchJobRow{
		Segments:      []byte(`[{"type":"title","text":"Hi","duration":1}]`),
		GlobalFilters: []byte(`{"bad":true}`),
	})
	if err == nil || !strings.Contains(err.Error(), "global filters") {
		t.Fatalf("global filters: %v", err)
	}
	err = processStitchBody(context.Background(), nil, t.TempDir(), t.TempDir(), &db.FindAndLockPendingStitchJobRow{
		DocumentSnapshot: []byte(`{`),
		Segments:         []byte(`[{"type":"title","text":"Hi","duration":1}]`),
	})
	if err == nil || !strings.Contains(err.Error(), "document") {
		t.Fatalf("document: %v", err)
	}
}
