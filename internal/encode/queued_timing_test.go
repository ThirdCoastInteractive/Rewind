package encode

import (
	"encoding/json"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestQueuedTimingPlanFrozenRangeAndRepeats(t *testing.T) {
	snap := stitch.RenderSnapshot{
		Document: stitch.Document{FPS: 30, Segments: []stitch.Segment{
			{ID: "teaser", Type: "video", VideoID: "show", DurationUS: 3e6, SourceInUS: 10e6, Speed: 2},
			{ID: "main", Type: "video", VideoID: "show", StartUS: 3e6, DurationUS: 5e6, SourceInUS: 12e6},
			{ID: "elsewhere", Type: "video", VideoID: "other", StartUS: 8e6, DurationUS: 3e6},
		}},
		Options: stitch.RenderOptions{Scope: "range", StartUS: 1e6, EndUS: 6e6},
	}
	snap.Document.Settings.Censor = &censor.Options{Enabled: true, Extra: "project"}
	revision := int64(7)
	row := &db.StitchExportHoldInputRow{Status: "queued", HasProject: true, ProjectRevision: revision,
		CurrentRevision: revision, ReviewStatus: stitch.ReviewUpload, UploadReadyRevision: &revision}
	for _, lexicon := range []string{"first", "second", ""} {
		snap.Options.Censor = &censor.Options{Enabled: lexicon != "", Extra: lexicon}
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		row.DocumentSnapshot = raw
		cuts, opt, err := queuedTimingPlan(row)
		if err != nil {
			t.Fatal(err)
		}
		if lexicon == "" {
			if len(cuts) != 0 || opt.Enabled {
				t.Fatal("disabled export inherited project filtering")
			}
			continue
		}
		if opt.Extra != lexicon || len(cuts) != 1 || len(cuts["show"]) != 2 {
			t.Fatalf("wrong lexicon or source groups: %+v %+v", opt, cuts)
		}
		first, second := cuts["show"][0], cuts["show"][1]
		if first.SourceStart != 12 || first.Duration != 2 || second.SourceStart != 12 || second.Duration != 3 {
			t.Fatalf("wrong source windows: %+v", cuts)
		}
	}
}

func TestQueuedTimingPlanSkipsStaleHeldOrClaimed(t *testing.T) {
	for _, change := range []func(*db.StitchExportHoldInputRow){
		func(r *db.StitchExportHoldInputRow) { r.Status = "processing" },
		func(r *db.StitchExportHoldInputRow) { r.CurrentRevision++ },
		func(r *db.StitchExportHoldInputRow) { r.HoldReason = "review" },
		func(r *db.StitchExportHoldInputRow) { r.ReviewStatus = stitch.ReviewUpload },
		func(r *db.StitchExportHoldInputRow) { r.DependsOn.Valid = true },
	} {
		row := &db.StitchExportHoldInputRow{Status: "queued", HasProject: true, DocumentSnapshot: []byte("unreadable")}
		change(row)
		if cuts, _, err := queuedTimingPlan(row); err != nil || len(cuts) != 0 {
			t.Fatalf("read an ineligible snapshot: %+v %v", row, err)
		}
	}
}
