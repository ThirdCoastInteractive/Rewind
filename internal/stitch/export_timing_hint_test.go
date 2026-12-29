package stitch

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestExportTimingHintNonblockingAndScoped(t *testing.T) {
	hints := make(chan pgtype.UUID, 1)
	job := RenderJob{Kind: "export", Status: "queued", ID: pgtype.UUID{Valid: true}}
	hintExportTiming(hints, job)
	job.Options.Censor = &censor.Options{}
	hintExportTiming(hints, job)
	job.Options.Censor.Enabled = true
	job.Kind = "frame"
	hintExportTiming(hints, job)
	job.Kind, job.Status = "export", "ready"
	hintExportTiming(hints, job)
	if len(hints) != 0 {
		t.Fatal("hint for disabled filtering or non-queued export")
	}
	job.Status = "queued"
	hintExportTiming(hints, job)
	want := job.ID
	job.ID.Bytes[0] = 1
	hintExportTiming(hints, job) // cannot block or displace a pending hint
	select {
	case got := <-hints:
		if got != want {
			t.Fatal("did not keep the first queued export")
		}
	default:
		t.Fatal("no hint for censored export")
	}
}
