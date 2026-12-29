package contextwindow

import (
	"testing"

	"thirdcoast.systems/rewind/internal/transcription"
)

func TestTranscriptReadyWithoutDatabase(t *testing.T) {
	speech := []byte(`[{"start":0,"end":4,"text":"hello"}]`)
	if transcriptReady(nil, nil, speech) {
		t.Fatal("missing duration was treated as ready")
	}
	zero := int32(0)
	if transcriptReady(&zero, nil, speech) {
		t.Fatal("non-positive duration was treated as ready")
	}
	short := int32(30)
	if transcriptReady(&short, nil, speech) {
		t.Fatal("short partial transcript was ready with empty coverage")
	}
	if !transcriptReady(&short, nil, []byte(`[{"start":0,"end":28.5,"text":"covers 95 percent"}]`)) {
		t.Fatal("short transcript with 95 percent actual coverage was not ready")
	}
	if transcriptReady(&short, nil, []byte(`[{"start":0,"end":28.4,"text":"below threshold"}]`)) {
		t.Fatal("short transcript below 95 percent coverage was ready")
	}
	long := int32(transcription.LongFileSeconds) + 10
	if transcriptReady(&long, nil, speech) {
		t.Fatal("long partial transcript was ready")
	}
	full := int32(1000)
	if !transcriptReady(&full, []byte(`[[0,999.5]]`), nil) {
		t.Fatal("coverage through duration-0.5 was not ready")
	}
	if transcriptReady(&full, []byte(`[[0,100],[200,1000]]`), speech) {
		t.Fatal("coverage gap was ready")
	}
}

func TestPartialTranscriptStaysUnreadyUntilDuration(t *testing.T) {
	cues := []byte(`[{"start":0,"end":280,"text":"landed while the download is open"}]`)
	if transcriptReady(nil, nil, cues) {
		t.Fatal("nil duration was full-file ready")
	}
	if transcriptReady(nil, []byte(`[[0,280]]`), cues) {
		t.Fatal("coverage without a finished length was full-file ready")
	}
}

func TestPlayablePrefixIsEligibleWithoutClosingTheFile(t *testing.T) {
	cues := []byte(`[{"start":0,"end":280,"text":"hello from the open download"},{"start":290,"end":340,"text":"past the published edge"}]`)
	through := 300.0
	if !PrefixEligible(true, &through, cues) {
		t.Fatal("cues ending inside playable_through were not prefix eligible")
	}
	if transcriptReady(nil, nil, cues) {
		t.Fatal("prefix eligibility treated the partial transcript as the whole file")
	}
	if PrefixEligible(false, &through, cues) {
		t.Fatal("closed ingest used the prefix pass")
	}
	if PrefixEligible(true, nil, cues) {
		t.Fatal("missing playable_through was prefix eligible")
	}
	short := 100.0
	if PrefixEligible(true, &short, cues) {
		t.Fatal("a cue ending past playable_through was the only speech and was still eligible")
	}
	inside := []byte(`[{"start":0,"end":90,"text":"inside the published file"}]`)
	if !PrefixEligible(true, &short, inside) {
		t.Fatal("a partial transcript bounded by playable_through was not prefix eligible")
	}
	silence := []byte(`[{"start":0,"end":90,"text":"[no audio]"}]`)
	if PrefixEligible(true, &short, silence) {
		t.Fatal("silence inside playable_through was prefix eligible")
	}
	if fullFilePrompt(PrefixPromptVersion) || GenerationVersion(PrefixPromptVersion) != PrefixPromptVersion {
		t.Fatal("prefix prompt collapsed onto the full-file pass")
	}
	if !fullFilePrompt(PromptVersion) || !fullFilePrompt(PromptVersion+":retry:example") {
		t.Fatal("full-file prompt identity changed")
	}
	fresh := FreshPrefixPromptVersion()
	if GenerationVersion(fresh) != fresh || fullFilePrompt(fresh) || fresh == PromptVersion {
		t.Fatalf("prefix retry identity collapsed: %s", fresh)
	}
}
