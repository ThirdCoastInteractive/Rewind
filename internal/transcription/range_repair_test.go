package transcription

import (
	"math"
	"testing"

	"github.com/google/uuid"
)

func TestRangeConfirmationBindsEditorInputs(t *testing.T) {
	id := pgtypeUUID(uuid.New())
	r := RepairRange{Start: 1.1, End: 2.3, Instructions: "name"}
	hash := r.Confirmation(id, "transcript")
	if r.Confirmation(id, "changed") == hash || r.Confirmation(pgtypeUUID(uuid.New()), "transcript") == hash {
		t.Fatal("confirmation survived a source change")
	}
	for _, other := range []RepairRange{{1.1001, 2.3, "name"}, {1.1, 2.31, "name"}, {1.1, 2.3, "new"}} {
		if other.Confirmation(id, "transcript") == hash {
			t.Fatalf("confirmation survived edit %+v", other)
		}
	}
	for _, bad := range []RepairRange{{math.NaN(), 1, ""}, {0, math.Inf(1), ""}, {-1, 0, ""}} {
		if bad.Validate() == nil {
			t.Fatalf("accepted invalid range %+v", bad)
		}
	}
}
