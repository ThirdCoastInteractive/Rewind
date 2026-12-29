package main

import (
	"testing"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
)

func TestReplacementContextOnlyForChangedArchive(t *testing.T) {
	job := &db.MlJob{Kind: "context_windows", Priority: 29, TranscriptHash: "old", InputHash: "old-timeline", PromptVersion: mlcore.PromptVersion}
	if replacementContext(job, "old") != nil || replacementContext(job, "") != nil {
		t.Fatal("unnecessary replacement")
	}
	next := replacementContext(job, "new")
	if next == nil || next.TranscriptHash != "new" || next.Priority != job.Priority || next.InputHash != "" {
		t.Fatalf("wrong replacement: %+v", next)
	}
	job.PromptVersion = contextwindow.PrefixPromptVersion
	if replacementContext(job, "new") != nil {
		t.Fatal("live job created an archive replacement")
	}
}

func TestArchiveAfterClearingLiveWindows(t *testing.T) {
	history := []*db.ListLiveContextJobsRow{{Status: "superseded"}, {Status: "failed"}}
	video := &db.Video{}
	if deferArchiveScoring(video, nil) || deferArchiveScoring(video, history) {
		t.Fatal("no completed live interval")
	}
	history = append(history, &db.ListLiveContextJobsRow{Status: "succeeded"})
	if !deferArchiveScoring(video, history) {
		t.Fatal("cleared live windows must not cause rescoring of provisional archive clips")
	}
	duration := int32(16326)
	video.DurationSeconds = &duration
	if !deferArchiveScoring(video, nil) {
		t.Fatal("long archives must not rescore provisional clips after every yield")
	}
}

func TestLiveWindowsResolveLocalEvidenceAtPublication(t *testing.T) {
	cues := []analysistimeline.Cue{{Start: 600, End: 603}, {Start: 604, End: 610}}
	got := liveWindows([]mlcore.Window{
		{CueStart: 1, CueEnd: 2, Start: 0, End: 5000, Shorts: []mlcore.Window{{CueStart: 2, CueEnd: 2}}},
		{CueStart: 45, CueEnd: 51, Start: 0, End: 600},
	}, cues, []int{111, 114})
	if len(got) != 1 || got[0].Start != 600 || got[0].End != 610 || got[0].CueStart != 111 || got[0].CueEnd != 114 {
		t.Fatalf("unbounded live windows %+v", got)
	}
	if len(got[0].Shorts) != 1 || got[0].Shorts[0].Start != 604 || got[0].Shorts[0].CueStart != 114 {
		t.Fatalf("short not grounded: %+v", got)
	}
}
