package censor

import "testing"

func TestResolveTimingTargetsDisambiguatesMeasuredRepeats(t *testing.T) {
	cues, err := LoadRich([]byte(`[{"start":10,"end":13,"text":"alpha alpha","words":[{"w":"alpha","start":10.1,"end":10.3,"source_measured":true},{"w":"alpha","start":10.4,"end":10.8,"source_measured":true}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	hits := WordHits(cues, Options{Enabled: true, Extra: "alpha"})
	if len(hits) != 2 || hits[0].Occurrence == nil || hits[1].Occurrence == nil {
		t.Fatalf("missing occurrences: %+v", hits)
	}
	target := TimingTarget{VideoID: "v", Word: "alpha", SourceTime: 10.2}
	if ResolveTimingTargets([]TimingTarget{target}, hits)[0].Resolved {
		t.Fatal("ambiguous legacy result")
	}
	target.Occurrence = hits[1].Occurrence
	target.SourceTime = 11.7
	result := ResolveTimingTargets([]TimingTarget{target}, hits)[0]
	if !result.Resolved || result.Start != 10.4 {
		t.Fatalf("failed to match precise occurrence: %+v", result)
	}
	hits[1].SourceMeasured = false
	if ResolveTimingTargets([]TimingTarget{target}, hits)[0].Resolved {
		t.Fatal("borrowed first occurrence's evidence")
	}
	hits[1].SourceMeasured = true
	cues[0].Text = "changed alpha alpha"
	if ResolveTimingTargets([]TimingTarget{target}, WordHits(cues, Options{Enabled: true, Extra: "alpha"}))[0].Resolved {
		t.Fatal("borrowed proof after cue changed")
	}
}
