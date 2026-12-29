package contextwindow

import (
	"testing"
	"thirdcoast.systems/rewind/internal/db"
)

func TestLiveChunkChoosesRecentCompleteRangeThenBackfill(t *testing.T) {
	tr := &db.VideoTranscript{Coverage: []byte(`[[0,300],[600,750],[750,930]]`),
		Cues: []byte(`[{"start":0,"end":8,"text":"first"},{"start":330,"end":350,"text":"partial"},{"start":640,"end":650,"text":"recent"},{"start":910,"end":915,"text":"still growing"}]`)}
	ready := [][2]float64{{750, 900}, {600, 750}}
	newest := LiveChunk{600, 900}
	w, hash, err := nextLiveChunk(930, tr, true, ready, nil)
	if err != nil || hash == "" || w != newest {
		t.Fatalf("latest chunk %+v hash=%q err=%v", w, hash, err)
	}
	job := &db.MlJob{PromptVersion: w.Prompt(), InputHash: w.Input()}
	if parsed, ok := LiveJob(job); !ok || parsed != w || fullFilePrompt(w.Prompt()) || GenerationVersion(w.Prompt()) != w.Prompt() {
		t.Fatal("identity lost")
	}
	job.InputHash += ":extra"
	if _, ok := LiveJob(job); ok {
		t.Fatal("mismatched job accepted")
	}
	job.InputHash = "live-context:700:1000"
	if _, ok := LiveJob(job); ok {
		t.Fatal("unaligned job accepted")
	}
	done := map[string]bool{newest.Prompt(): true}
	w, _, err = nextLiveChunk(930, tr, true, ready, done)
	if err != nil || w != (LiveChunk{0, 300}) {
		t.Fatalf("backfill crossed transcript gap: %+v %v", w, err)
	}
	done[w.Prompt()] = true
	if _, hash, err := nextLiveChunk(930, tr, false, nil, done); err != nil || hash != "" {
		t.Fatal("queued incomplete or duplicate work")
	}
}

func TestLiveChunkWaitsForSpeakerCoverageButEventuallyUsesTranscript(t *testing.T) {
	tr := &db.VideoTranscript{Coverage: []byte(`[[0,300]]`), Cues: []byte(`[{"start":5,"end":15,"text":"hello"}]`)}
	for _, tc := range []struct {
		through     float64
		speaker, ok bool
	}{
		{299, false, false}, {300, false, true}, {350, true, false}, {599, true, false}, {600, true, true},
	} {
		_, hash, err := nextLiveChunk(tc.through, tr, tc.speaker, [][2]float64{{0, 150}}, nil)
		if err != nil || (hash != "") != tc.ok {
			t.Fatalf("case %+v: hash=%q, err=%v", tc, hash, err)
		}
	}
}

func TestLiveChunkStableWhenEarlierHoleFillsAndLaterAudioArrives(t *testing.T) {
	w := LiveChunk{300, 600}
	through := 700.0
	v := &db.Video{IngestOpen: true, PlayableThrough: &through}
	tr := &db.VideoTranscript{Coverage: []byte(`[[300,600]]`), Cues: []byte(`[{"start":300,"end":309,"text":"stable"}]`)}
	first, ids, original, err := w.Evidence(v, tr)
	if err != nil || len(first) != 1 || ids[0] != 1 || original == "" {
		t.Fatalf("first evidence %+v ids=%v err=%v", first, ids, err)
	}
	tr.Coverage = []byte(`[[0,660]]`)
	tr.Cues = []byte(`[{"start":295,"end":300,"text":"earlier"},{"start":300,"end":309,"text":"stable","words":[{"p":0.6}]},{"start":380,"end":390,"text":"[no audio]"},{"start":599,"end":605,"text":"later"}]`)
	next, ids, hash, err := w.Evidence(v, tr)
	if err != nil || len(next) != 1 || ids[0] != 2 || hash != original {
		t.Fatalf("append invalidated live chunk: ids=%v err=%v", ids, err)
	}
	tr.Cues = []byte(`[{"start":300,"end":309,"text":"corrected"}]`)
	if _, _, hash, _ := w.Evidence(v, tr); hash == original {
		t.Fatal("changed evidence reused")
	}
	v.IngestOpen = false
	if _, _, hash, _ := w.Evidence(v, tr); hash != "" {
		t.Fatal("closed recording accepted")
	}
}
