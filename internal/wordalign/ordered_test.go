package wordalign

import (
	"context"
	"testing"
	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestOrderedRecoveryNeedsEverySpokenWordAndAnIndependentAnchor(t *testing.T) {
	cues, err := censor.LoadRich([]byte(`[{"start":1,"end":3,"text":"The fucking air, bro.","words":[{"text":"The","start":2.03,"end":2.41},{"text":"fucking","start":2.41,"end":2.86},{"text":"air,","start":1.41,"end":1.8},{"text":"bro","start":2.11,"end":2.30}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"match", "weak", "missing", "disagree", "different", "noAnchor", "repeat", "confirmed"} {
		t.Run(mode, func(t *testing.T) {
			task := measureTask{source: &SourceMeasurements{path: "sample", lang: "en"}, cue: cues[0], recheck: []int{1}}
			if mode == "repeat" {
				task.neighbors.After = &censor.RichCue{Start: 3, End: 4, Text: "fucking"}
			}
			if mode == "confirmed" {
				task.cue.Words[2].SourceMeasured = true
				defer func() { task.cue.Words[2].SourceMeasured = false }()
			}
			calls := 0
			client := measureFunc(func(r alignment.Request, pad int64) []alignment.Word {
				calls++
				if r.Text != "the fucking air bro" {
					t.Fatalf("text=%s", r.Text)
				}
				good, bad := .78, .2
				ws := []alignment.Word{
					{Text: "the", StartUS: 2130000, EndUS: 2230000, Score: &good},
					{Text: "fucking", StartUS: 2330000, EndUS: 2820000, Score: &good},
					{Text: "air", StartUS: 3020000, EndUS: 3180000, Score: &good},
					{Text: "bro", StartUS: 3200000, EndUS: 3380000, Score: &good}}
				switch mode {
				case "weak":
					ws[2].Score = &bad
				case "missing":
					ws = ws[:3]
				case "different":
					ws[2].Text = "bear"
				case "noAnchor":
					ws[0].StartUS = 1950000
					ws[0].EndUS = 2040000
				case "disagree":
					if pad == 320000 {
						ws[1].EndUS -= 120000
					}
				}
				return ws
			})
			p := unconfirmedWords(task.cue)
			if err := task.recoverOrder(context.Background(), client, p); err != nil {
				t.Fatal(err)
			}
			got := applyPlaybackMeasurements(task.cue, p, nil, task.recheck)
			if got.Words[1].SourceMeasured != (mode == "match") {
				t.Fatalf("wrong decision %+v", got)
			}
			if mode == "match" && (calls != 2 || *got.Words[2].Start != 3.02 || *task.cue.Words[2].Start != 1.41 || got.Text != task.cue.Text) {
				t.Fatal("incomplete phrase or changed transcript")
			}
		})
	}
}
