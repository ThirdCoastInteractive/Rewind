package diarize

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

func TestDiarizeAlreadyCoversBlankFingerprint(t *testing.T) {
	present, stamp := diarizeAlreadyCovers("", diarizeRegionPolicy)
	if !present || !stamp {
		t.Fatalf("blank stored fingerprint present=%v stamp=%v", present, stamp)
	}
	present, stamp = diarizeAlreadyCovers(diarizeRegionPolicy, diarizeRegionPolicy)
	if !present || stamp {
		t.Fatalf("matching policy present=%v stamp=%v", present, stamp)
	}
	present, stamp = diarizeAlreadyCovers("other-policy", diarizeRegionPolicy)
	if present || stamp {
		t.Fatalf("different policy present=%v stamp=%v", present, stamp)
	}
	present, stamp = diarizeAlreadyCovers("stored", "")
	if !present || stamp {
		t.Fatalf("empty current policy present=%v stamp=%v", present, stamp)
	}
}

func TestSpeakersCurrent(t *testing.T) {
	turns := []byte(`[{"start":0,"end":1.5,"speaker":"speaker_0"}]`)
	if !SpeakersCurrent("abc", "media", "media", turns) {
		t.Fatal("matching source and usable turns should be current")
	}
	if SpeakersCurrent("abc", "old", "media", turns) {
		t.Fatal("a changed media file is not current")
	}
	if SpeakersCurrent("", "media", "media", turns) {
		t.Fatal("a missing model fingerprint is not current")
	}
	if SpeakersCurrent("abc", "media", "media", []byte(`not-json`)) {
		t.Fatal("invalid turns are not current")
	}
	if !SpeakersCurrent("abc", "media", "media", []byte(`[]`)) {
		t.Fatal("an empty turn list is a finished result")
	}
	if SpeakersCurrent("abc", "", "media", turns) || SpeakersCurrent("abc", "media", "", turns) {
		t.Fatal("blank fingerprints are not current")
	}
}

func TestDiarizeMaxSpeakersPrompt(t *testing.T) {
	if promptVersionForSpeakers(0) != PromptVersion || promptVersionForSpeakers(20) != PromptVersion || promptVersionForSpeakers(21) != PromptVersion || promptVersionForSpeakers(-1) != PromptVersion {
		t.Fatalf("plain prompts 0=%q 20=%q 21=%q -1=%q", promptVersionForSpeakers(0), promptVersionForSpeakers(20), promptVersionForSpeakers(21), promptVersionForSpeakers(-1))
	}
	for _, n := range []int{1, 8, 19} {
		want := PromptVersion + ";max_speakers=" + strconv.Itoa(n)
		if got := promptVersionForSpeakers(n); got != want {
			t.Fatalf("cap %d prompt %q", n, got)
		}
		if got := MaxSpeakersFromPrompt(want); got != n {
			t.Fatalf("parsed %d as %d", n, got)
		}
	}
	if MaxSpeakersFromPrompt(PromptVersion) != MaxSpeakers || MaxSpeakersFromPrompt("") != MaxSpeakers {
		t.Fatal("missing suffix")
	}
	if MaxSpeakersFromPrompt(PromptVersion+";max_speakers=") != MaxSpeakers || MaxSpeakersFromPrompt(PromptVersion+";max_speakers=0") != MaxSpeakers || MaxSpeakersFromPrompt(PromptVersion+";max_speakers=99") != MaxSpeakers {
		t.Fatal("unusable suffix")
	}
	if MaxSpeakersFromPrompt("prefix;max_speakers=8;tail") != 8 {
		t.Fatal("embedded suffix")
	}
}

func TestDiarizeEnqueueAgainWithMaxMissingVideo(t *testing.T) {
	if err := EnqueueAgainWithMax(context.Background(), nil, "", "", 8); err == nil || !strings.Contains(err.Error(), "missing video") {
		t.Fatal(err)
	}
	if err := EnqueueAgainWithMax(context.Background(), nil, "not-a-uuid", "", 8); err == nil || !strings.Contains(err.Error(), "missing video") {
		t.Fatal(err)
	}
}
