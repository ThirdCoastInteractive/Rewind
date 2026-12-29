package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestHeldDisputePlannerToWorker(t *testing.T) {
	const raw = `[
	{"start":1000,"end":1002,"text":"a fuck now","words":[{"w":"a","start":1000,"end":1000.4},{"w":"fuck","start":1000.81,"end":1001.01},{"w":"now","start":1001.4,"end":1001.81}]},
	{"start":1010,"end":1012,"text":"no fuck here","words":[{"w":"no","start":1010,"end":1010.3},{"w":"fuck","start":1010.4,"end":1010.6},{"w":"here","start":1011,"end":1012}]},
	{"start":1027,"end":1029,"text":"no fuck yes","words":[{"w":"no","start":1027,"end":1027.3},{"w":"yes","start":1028.2,"end":1029}]}
	]`
	var saved []captions.Cue
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		t.Fatal(err)
	}
	cues, err := censor.LoadRich([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	video := pgtype.UUID{Valid: true, Bytes: [16]byte{11}}
	frozen := censor.Options{Enabled: true}
	flags := censor.WordHits(cues, frozen)
	if len(flags) != 3 || !flags[0].Aligned || flags[2].Aligned {
		t.Fatalf("fixture: %+v", flags)
	}
	first := censor.TimingTarget{VideoID: video.String(), SourceTime: 1000.81, Word: "fuck", Occurrence: flags[0].Occurrence}
	missing := censor.TimingTarget{VideoID: video.String(), SourceTime: 1027, Word: "fuck", Occurrence: flags[2].Occurrence}
	for _, tc := range []struct {
		name        string
		length      float64
		count       int
		rejectFirst bool
	}{
		{"native", 41, 1, false}, {"native and missing", 67, 2, false}, {"one remains disputed", 67, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targets := []censor.TimingTarget{first}
			if tc.length > 41 {
				targets = append(targets, missing)
			}
			r, ok := transcription.ExportPassage(targets, 2000)
			if !ok || r.Start != 980 || r.End-r.Start != tc.length {
				t.Fatalf("range %+v", r)
			}
			duration := int32(2000)
			p, err := r.Plan(video, &db.TranscriptRangeStateRow{DurationSeconds: &duration, Fingerprint: "saved"})
			if err != nil {
				t.Fatal(err)
			}
			transcription.MarkExportPassageRepair(p)
			job := &db.MlJob{VideoID: p.VideoID, Kind: p.Kind, RangeStart: p.RangeStart, RangeEnd: p.RangeEnd, PromptVersion: p.PromptVersion, RepairTranscript: p.RepairTranscript}
			if !transcription.IsExportPassageRepair(job) {
				t.Fatal("worker would not load held export evidence")
			}
			wrong := first
			wrong.VideoID = "other recording"
			stale := censor.TimingTarget{VideoID: video.String(), SourceTime: 1010.4, Word: "fuck", Occurrence: &censor.Occurrence{CueStart: 1010, CueEnd: 1012, Fingerprint: "stale"}}
			report, err := json.Marshal(map[string]any{"unconfirmed_words": []censor.TimingTarget{first, wrong, stale}, "unaligned_words": targets[1:]})
			if err != nil {
				t.Fatal(err)
			}
			row := &db.HeldExportsForTimingJobRow{CensorOptions: `{"enabled":true}`, CensorResult: report}
			calls := 0
			probe := func(ctx context.Context, path, target string, c censor.RichCue) (passageSpan, bool, error) {
				calls++
				if _, ok := ctx.Deadline(); !ok || path != "recording" || target != "fuck" || c.End-c.Start != 2 || c.Start == 1010 {
					t.Fatalf("unexpected verification for %q in %+v", target, c)
				}
				s := passageSpan{Start: c.Start + .75, End: c.Start + 1.03, Score: .81, Following: []string{"now", "today"}}
				if c.Start == 1027 {
					s.Following[0] = "yes"
				}
				other := s
				if tc.rejectFirst && c.Start == 1000 {
					other.Start += .16
				}
				got, ok := agreedVoice([]passageSpan{s, other}, c)
				return got, ok, nil
			}
			updated, n, err := verifyHeldDisputes(context.Background(), job, []*db.HeldExportsForTimingJobRow{row, row}, []byte(raw), saved, "recording", probe)
			if err != nil || calls != len(targets) || n != tc.count {
				t.Fatalf("calls=%d changed=%d err=%v, %s", calls, n, err, updated)
			}
			got, err := censor.LoadRich(updated)
			if err != nil {
				t.Fatal(err)
			}
			hits := censor.WordHits(got, frozen)
			if len(hits) != 3 || hits[0].SourceMeasured == tc.rejectFirst || hits[1].SourceMeasured || hits[2].SourceMeasured != (tc.length > 41) {
				t.Fatalf("wrong occurrences changed: %+v", hits)
			}
		})
	}
}

func TestHeldDisputeRejectsAmbiguousLexemes(t *testing.T) {
	opt := censor.Options{Enabled: true}
	if got := disputeLexeme(`raging."Fuck,`, opt); got != "fuck" {
		t.Fatalf("compound target %q", got)
	}
	if got := disputeLexeme("fuck fuck", opt); got != "" {
		t.Fatalf("ambiguous target %q", got)
	}
	if got := disputeLexeme("fuck", censor.Options{}); got != "" {
		t.Fatalf("disabled target %q", got)
	}
}
