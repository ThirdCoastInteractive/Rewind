package mcp

import (
	"bytes"
	"strings"
	"testing"
)

func TestDecodeTranscriptCuesLongStream(t *testing.T) {
	const cue = `{"start":0,"end":1,"text":"hello","words":[{"w":"hello","start":0,"end":1}]}`
	const count = (8<<20)/len(cue) + 1
	raw := append([]byte{'['}, bytes.Repeat([]byte(cue+","), count)...)
	raw[len(raw)-1] = ']'
	got, err := decodeTranscriptCues(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != count || len(got[count-1].Words) != 1 || got[count-1].Words[0].Text != "hello" {
		t.Fatal("lost cues or word timing data at the end of a long transcript")
	}
}

func TestDecodeTranscriptCuesLimit(t *testing.T) {
	if _, err := decodeTranscriptCues(make([]byte, maxTranscriptCueBytes+1)); err == nil || !strings.Contains(err.Error(), "transcript cues exceed") {
		t.Fatalf("expected size error before decoding, got %v", err)
	}
}
