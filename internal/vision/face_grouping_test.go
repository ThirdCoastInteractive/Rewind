package vision

import (
	"testing"
)

func TestFaceReconciliationEligibility(t *testing.T) {
	base := FaceReconciliationProposal{
		SourceFaces: 179, SourceSupported: 153, SourceBins: 36,
		TargetAnchors: 7, TargetSupported: 6, TargetBins: 5,
		MeanDistance: .365245, NextTargetDistance: 1, TargetPopulation: 1,
	}
	if !faceReconciliationEligible(base) {
		t.Fatal("strong multi-frame match should be eligible")
	}
	tests := []struct {
		name string
		edit func(*FaceReconciliationProposal)
	}{
		{"weak source support", func(p *FaceReconciliationProposal) { p.SourceSupported = 143 }},
		{"weak reciprocal support", func(p *FaceReconciliationProposal) { p.TargetSupported = 5 }},
		{"too few source bins", func(p *FaceReconciliationProposal) { p.SourceBins = 2 }},
		{"too few target bins", func(p *FaceReconciliationProposal) { p.TargetBins = 1 }},
		{"ambiguous target", func(p *FaceReconciliationProposal) { p.NextTargetDistance = p.MeanDistance + .049 }},
		{"co-occurring people", func(p *FaceReconciliationProposal) { p.HasCooccurrence = true }},
		{"too few anchors", func(p *FaceReconciliationProposal) { p.TargetAnchors = 2 }},
		{"too many competing targets", func(p *FaceReconciliationProposal) { p.TargetPopulation = 17 }},
		{"target observation cap exceeded", func(p *FaceReconciliationProposal) { p.TargetObservationOverflow = true }},
		{"excess mean distance", func(p *FaceReconciliationProposal) { p.MeanDistance = .401 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := base
			tt.edit(&p)
			if faceReconciliationEligible(p) {
				t.Fatal("proposal unexpectedly eligible")
			}
		})
	}
}
