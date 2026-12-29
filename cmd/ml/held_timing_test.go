package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestHeldTimingResolutionIsPerTargetAndFrozenLexicon(t *testing.T) {
	video := pgtype.UUID{Valid: true}
	first := censor.TimingTarget{VideoID: video.String(), SourceTime: 1000.81, Word: "alpha"}
	second := censor.TimingTarget{VideoID: video.String(), SourceTime: 1026.4, Word: "beta"}
	passage, ok := transcription.ExportPassage([]censor.TimingTarget{first, second}, 5000)
	if !ok || passage.End-passage.Start != 67 {
		t.Fatalf("unexpected passage: %+v", passage)
	}
	job := &db.MlJob{VideoID: video, RangeStart: &passage.Start, RangeEnd: &passage.End}
	row := &db.HeldExportsForTimingJobRow{Attempts: 1, ProjectRevision: 7, CensorOptions: `{"enabled":true,"extra":"alpha,beta"}`}
	row.CensorResult, _ = json.Marshal(map[string]any{"enabled": true, "unconfirmed_words": []censor.TimingTarget{first, second}})
	cues, err := censor.LoadRich([]byte(`[{"start":1000,"end":1003,"text":"alpha","words":[{"w":"alpha","start":1000.81,"end":1001.17,"source_measured":true}]},
	{"start":1026,"end":1028,"text":"beta","words":[{"w":"beta","start":1026.40,"end":1026.68}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	source := timingSource{cues: cues}
	report := evaluateTimingReport(job, row, source)
	if report.Resolved != 1 || report.Remaining != 1 || !strings.Contains(report.diagnostic(), "1026.400s") || len(report.next(job, row)) != 0 {
		t.Fatalf("partial recovery: %+v", report)
	}
	for i := range 44 {
		cue := censor.RichCue{Text: "elsewhere", Start: float64(i), End: float64(i + 1)}
		source.cues = append(source.cues, cue)
	}
	if got := evaluateTimingReport(job, row, source); got.Resolved != 1 || got.Remaining != 1 {
		t.Fatalf("unrelated changes: %+v", got)
	}
	source.cues[1].Words[0].SourceMeasured = true
	if got := evaluateTimingReport(job, row, source); got.Resolved != 2 || got.Remaining != 0 || got.diagnostic() != "" {
		t.Fatalf("resolved: %+v", got)
	}
	row.CensorOptions = `{"enabled":true,"extra":"alpha"}`
	if got := evaluateTimingReport(job, row, source); got.Resolved != 1 || got.Remaining != 1 {
		t.Fatalf("changed lexicon reused a different export's evidence: %+v", got)
	}
}

func TestHeldTimingChainRequiresProgressAndNewPassage(t *testing.T) {
	video := pgtype.UUID{Valid: true}
	first := censor.TimingTarget{VideoID: video.String(), SourceTime: 1000.81, Word: "alpha"}
	second := censor.TimingTarget{VideoID: video.String(), SourceTime: 1026.4, Word: "beta"}
	passage, _ := transcription.ExportPassage([]censor.TimingTarget{first}, 5000)
	if passage.End-passage.Start != 41 {
		t.Fatalf("unexpected passage: %+v", passage)
	}
	job := &db.MlJob{VideoID: video, RangeStart: &passage.Start, RangeEnd: &passage.End}
	row := &db.HeldExportsForTimingJobRow{Attempts: 1, ProjectRevision: 7}
	report := timingReport{Resolved: 1, Remaining: 1, Targets: []censor.TimingResolution{{Target: first, Resolved: true}, {Target: second}}}
	if next := report.next(job, row); len(next) != 1 || next[0] != second {
		t.Fatal("new passage not selected")
	}
	row.PriorPassages = 2
	if len(report.next(job, row)) != 0 {
		t.Fatal("exceeded dependency budget")
	}
	row.PriorPassages = 0
	row.Attempts = 4
	if len(report.next(job, row)) != 0 {
		t.Fatal("exceeded claim budget")
	}
}
