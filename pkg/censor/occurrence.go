package censor

import (
	"crypto/sha256"
	"fmt"
)

// TimingTarget keeps the source identity independent of the number of
// placements on the export timeline. Legacy failures lack Occurrence.
type TimingTarget struct {
	Word       string      `json:"word"`
	ExportTime float64     `json:"export_time"`
	VideoID    string      `json:"video_id"`
	SourceTime float64     `json:"source_time"`
	Occurrence *Occurrence `json:"occurrence,omitempty"`
}

// Index counts hits in this cue under the export's frozen lexicon.
// Fingerprint excludes word times so timing-only repairs keep their identity.
type Occurrence struct {
	CueStart    float64 `json:"cue_start"`
	CueEnd      float64 `json:"cue_end"`
	SourceEnd   float64 `json:"source_end,omitempty"`
	Index       int     `json:"index"`
	Fingerprint string  `json:"fingerprint"`
	Transcript  string  `json:"transcript,omitempty"`
}

func identifyHits(cue RichCue, hits []Hit) {
	if len(hits) == 0 {
		return
	}
	h := sha256.New()
	fmt.Fprintf(h, "%g|%g|%q", cue.Start, cue.End, cue.Text)
	for _, hit := range hits {
		fmt.Fprintf(h, "|%q", hit.Word)
	}
	key := fmt.Sprintf("%x", h.Sum(nil))
	for i := range hits {
		hits[i].Occurrence = &Occurrence{CueStart: cue.Start, CueEnd: cue.End, SourceEnd: hits[i].End, Index: i, Fingerprint: key}
	}
}
