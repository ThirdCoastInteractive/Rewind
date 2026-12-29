package mcp

import (
	"encoding/json"
	"testing"
)

func TestStoredTranscriptCoveragePartialCues(t *testing.T) {
	cues := []byte(`[{"start":312,"end":9000,"text":"a"},{"start":8900,"end":17700,"text":"b"}]`)
	rep := storedTranscriptCoverage(29148, nil, cues)
	if rep.Complete {
		t.Fatal("cues from 312 to 17700 of 29148 are not complete")
	}
	if len(rep.Ranges) == 0 || rep.Ranges[0].Start != 312 || rep.Ranges[len(rep.Ranges)-1].End != 17700 {
		t.Fatalf("ranges %+v", rep.Ranges)
	}
	raw, err := json.Marshal(rep.Ranges)
	if err != nil || len(raw) == 0 || raw[0] != '[' {
		t.Fatalf("ranges json %s", raw)
	}
}

func TestStoredTranscriptCoverageFullWithinSlack(t *testing.T) {
	cues := []byte(`[{"start":20,"end":1800,"text":"a"},{"start":2000,"end":3560,"text":"b"}]`)
	rep := storedTranscriptCoverage(3600, []byte("[]"), cues)
	if rep.Complete {
		t.Fatalf("gap leaves less than 95 percent actual coverage, expected partial: %+v", rep)
	}
	if rep.Ranges[0].Start != 20 || rep.Ranges[len(rep.Ranges)-1].End != 3560 {
		t.Fatalf("ranges %+v", rep.Ranges)
	}
}

func TestStoredTranscriptCoverageEmptyJSONUsesCues(t *testing.T) {
	cues := []byte(`[{"start":0,"end":120,"text":"hello"}]`)
	rep := storedTranscriptCoverage(120, []byte("null"), cues)
	raw, err := json.Marshal(rep.Ranges)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) == "null" || raw[0] != '[' {
		t.Fatalf("ranges %s", raw)
	}
	if !rep.Complete || rep.Ranges[0].Start != 0 || rep.Ranges[0].End != 120 {
		t.Fatalf("%+v", rep)
	}
}
