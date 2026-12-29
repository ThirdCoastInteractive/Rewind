package wordalign

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestAdjacentTurnUpgradeLimitedToUniqueAnchoredRepeat(t *testing.T) {
	at := 34.11
	task := measureTask{cue: censor.RichCue{Words: []censor.RichWord{
		{Text: "you"}, {Text: "word", Start: &at}, {Text: "again"},
	}}, recheck: []int{1}}
	if task.phraseSuffix() != recoverySuffix {
		t.Fatal("unrelated cache entry was invalidated")
	}
	task.neighbors.Before = &censor.RichCue{Start: 31, End: 34, Text: "a word here"}
	if task.phraseSuffix() != ".phrase-v10-dialogue" {
		t.Fatal("adjacent repeat needs separated speech")
	}
	task.cue.Words[2].Text = "word"
	if task.overlappingTurn(1) {
		t.Fatal("ambiguous copy within the same caption")
	}
}

func TestPhraseUpgradeRepairsCachedDisputeAndPreservesSource(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			Text string
			Pad  float64 `json:"context_pad"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Text != "buy some fucking shoes man" || (body.Pad != .04 && body.Pad != .28) {
			t.Errorf("unexpected request %+v: %v", body, err)
		}
		end := 3.27
		if body.Pad == .28 {
			end = 3.31
		}
		json.NewEncoder(w).Encode(map[string]any{"state": "valid", "words": []any{
			map[string]any{"text": "buy", "start": 2.4, "end": 2.6, "score": .81},
			map[string]any{"text": "some", "start": 2.7, "end": 2.85, "score": .9},
			map[string]any{"text": "fucking", "start": 2.93, "end": end, "score": .77},
			map[string]any{"text": "shoes", "start": 3.47, "end": 3.62, "score": .6},
			map[string]any{"text": "man", "start": 3.68, "end": 3.77, "score": .53},
		}})
	}))
	defer srv.Close()
	t.Setenv("ALIGNMENT_URL", srv.URL)
	for _, gap := range []bool{false, true} {
		s := &SourceMeasurements{path: "sample", lang: "en", directory: t.TempDir()}
		cues, err := censor.LoadRich([]byte(`[{"start":0,"end":4,"text":"Just buy some fucking shoes man","words":[{"text":"Just","start":1,"end":2.3},{"text":"buy","start":2.4,"end":2.6},{"text":"some","start":2.7,"end":2.85},{"text":"fucking","start":3.35,"end":3.42},{"text":"shoes","start":3.46,"end":3.61},{"text":"man","start":3.67,"end":3.8}]}]`))
		if err != nil {
			t.Fatal(err)
		}
		if gap {
			cues[0].Words[3].Start, cues[0].Words[3].End = nil, nil
		}
		old := cues[0].Words[3].Start
		task := s.playbackTask(cues, 0, cues[0], nil, censor.PlaybackCensorWords(cues[0], censorOn()))
		if _, err := task.save(unconfirmedWords(cues[0])); err != nil {
			t.Fatal(err)
		}
		before := calls.Load()
		for _, wait := range []bool{true, false} {
			got, pending, err := s.Apply(context.Background(), cues, 0, censorOn(), wait)
			if err != nil || pending {
				t.Fatalf("apply: pending %v error %v", pending, err)
			}
			hits := censor.WordHits([]censor.RichCue{got}, censorOn())
			if len(hits) != 1 || !hits[0].SourceMeasured || hits[0].Start != 2.93 || hits[0].End != 3.31 || cues[0].Words[3].Start != old || got.Words[1].Start != cues[0].Words[1].Start {
				t.Fatalf("gap %v, bad positions %+v", gap, hits)
			}
		}
		if calls.Load()-before != 2 {
			t.Fatalf("expected two measurements, got %d", calls.Load()-before)
		}
	}
}

func TestPhraseRecoveryRefusesAmbiguousOrUncorroboratedTiming(t *testing.T) {
	a, b := 1.1, 1.4
	for _, mode := range []string{"repeat", "no anchor", "wrong anchor", "low score", "disagree", "reversed", "outside"} {
		t.Run(mode, func(t *testing.T) {
			cue := censor.RichCue{Start: 1, End: 3, Text: "hey fuck", Words: []censor.RichWord{{Text: "hey", Start: &a, End: &b}, {Text: "fuck"}}}
			if mode == "repeat" {
				cue.Words[0].Text = "fuck"
			}
			if mode == "no anchor" {
				cue.Words[0].Start = nil
			}
			client := measureFunc(func(_ alignment.Request, pad int64) []alignment.Word {
				if mode == "repeat" || mode == "no anchor" {
					t.Fatal("ambiguous request sent")
				}
				score := .9
				anchor := alignment.Word{Text: "hey", StartUS: 1100000, EndUS: 1400000, Score: &score}
				word := alignment.Word{Text: "fuck", StartUS: 1520000, EndUS: 1900000, Score: &score}
				switch mode {
				case "wrong anchor":
					anchor.EndUS = 2100000
				case "low score":
					score = .25
				case "disagree":
					if pad == 280000 {
						word.EndUS += 200000
					}
				case "reversed":
					word.StartUS = 1000000
					word.EndUS = 1080000
				case "outside":
					word.StartUS = 2900000
					word.EndUS = 3100000
				}
				return []alignment.Word{anchor, word}
			})
			task := measureTask{source: &SourceMeasurements{path: "sample", lang: "en"}, cue: cue, recheck: []int{1}}
			p := unconfirmedWords(cue)
			if err := task.recoverPhrase(context.Background(), client, p, task.unresolved(p)); err != nil || !p[1].Untimed {
				t.Fatalf("accepted %+v, err %v", p, err)
			}
		})
	}
}

func TestSpeechRechecksStaleCaptionOrder(t *testing.T) {
	cues, err := censor.LoadRich([]byte(`[{"start":1,"end":2,"text":"great fucking show","words":[{"text":"great","start":1.5,"end":1.8},{"text":"fucking","start":1.4,"end":1.5},{"text":"show","start":1.5,"end":1.7}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	cue := cues[0]
	w := alignment.Word{Text: "fucking", StartUS: 1850000, EndUS: 2250000, SourceMeasured: true, SpeechContext: &[4]string{"", "great", "show", ""}}
	check := func(want bool) {
		t.Helper()
		got := applyPlaybackMeasurements(cue, map[int]alignment.Word{1: w}, nil, []int{1})
		hits := censor.WordHits([]censor.RichCue{got}, censorOn())
		if len(hits) != 1 || hits[0].SourceMeasured != want || !hits[0].Aligned || want && (hits[0].Start != 1.85 || hits[0].End != 2.25) {
			t.Fatalf("wanted %v, got %+v", want, hits)
		}
	}
	check(true)
	cue.Words[2].SourceMeasured = true
	check(false)
	cue.Words[2].SourceMeasured = false
	w.SpeechContext[2] = "other"
	check(false)
	w.SpeechContext = nil
	check(false)
	task := measureTask{neighbors: cueNeighbors{After: &censor.RichCue{Start: 2, End: 3, Text: "Fucking again!"}}}
	if !task.neighborConflict("fucking", w) {
		t.Fatal("displaced into repeated word")
	}
	task.neighbors.After.Start = 2.8
	if task.neighborConflict("fucking", w) {
		t.Fatal("unrelated later caption")
	}
}

func TestSpeechCrossesCaptionOnlyWithNearbyContext(t *testing.T) {
	start := 1.5
	cue := censor.RichCue{Start: 1, End: 2, Words: []censor.RichWord{{Text: "a"}, {Text: "total"}, {Text: "fuck", Start: &start}}}
	w := alignment.Word{Text: "fuck", StartUS: 2500000, EndUS: 2900000, SourceMeasured: true, SpeechContext: &[4]string{"a", "total", "", ""}}
	if !speechFits(cue, 2, w) {
		t.Fatal("confirmed phrase not recovered")
	}
	w.SpeechContext[0] = "different"
	if speechFits(cue, 2, w) {
		t.Fatal("one anchor insufficient at large drift")
	}
	w.StartUS, w.EndUS = 1990000, 2350000
	if !speechFits(cue, 2, w) {
		t.Fatal("near edge with intact neighbor")
	}
	w.SpeechContext[0] = "a"
	w.StartUS, w.EndUS = 2610000, 2960000
	if speechFits(cue, 2, w) {
		t.Fatal("outside bounded search")
	}
}

func TestSpeechUpgradeReusesConfirmedPatches(t *testing.T) {
	s := &SourceMeasurements{directory: t.TempDir(), path: "source", lang: "en"}
	cue := censor.RichCue{Start: 0, End: 2, Words: []censor.RichWord{{Text: "fuck"}, {Text: "shit"}}}
	task := s.playbackTask([]censor.RichCue{cue}, 0, cue, nil, []int{0, 1})
	base := unconfirmedWords(cue)
	if _, err := task.save(base); err != nil {
		t.Fatal(err)
	}
	old := task
	old.key += ".phrase-v1"
	base[0] = alignment.Word{Text: "fuck", StartUS: 200000, EndUS: 420000}
	if _, err := old.save(base); err != nil {
		t.Fatal(err)
	}
	patches, ready := task.read()
	if ready || patches[0].Untimed || !patches[1].Untimed {
		t.Fatal("did not retain partial recovery")
	}
	latest := task
	latest.key += recoverySuffix
	if _, err := latest.save(patches); err != nil {
		t.Fatal(err)
	}
	if _, ok := task.read(); !ok {
		t.Fatal("unresolved word retried indefinitely")
	}
}

func TestIsolatedSpeechOverlapsAnotherCaption(t *testing.T) {
	cues, err := censor.LoadRich([]byte(`[{"start":2.68,"end":3.4,"text":"you're not a fucking spy","words":[{"text":"You're","start":2.68,"end":2.82},{"text":"not","start":2.82,"end":2.89},{"text":"a","start":2.89,"end":2.9},{"text":"fucking","start":3,"end":3.08},{"text":"spy","start":3.08,"end":3.4}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	cue := cues[0]
	w := alignment.Word{Text: "fucking", StartUS: 1961000, EndUS: 2366000, SourceMeasured: true, SpeechContext: &[4]string{"not", "a", "", ""}}
	if speechFits(cue, 3, w) {
		t.Fatal("mixed voice cannot displace three words")
	}
	w.IsolatedPrefix = &[3]string{"you're", "not", "a"}
	if !speechFits(cue, 3, w) {
		t.Fatal("matching isolated phrase not recovered")
	}
	w.IsolatedPrefix[0] = "we're"
	if speechFits(cue, 3, w) {
		t.Fatal("wrong phrase accepted")
	}
	w.IsolatedPrefix[0] = "you're"
	cue.Words[0].SourceMeasured = true
	if speechFits(cue, 3, w) {
		t.Fatal("displaced verified word")
	}
}
