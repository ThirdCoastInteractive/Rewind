package analysistimeline

import "testing"

func TestThreeSpeakerWordRequiresAllStreams(t *testing.T) {
	turns := []Turn{
		{Start: 1, End: 4, Speaker: "A", Separated: []SeparatedWord{{2, "Wait."}}},
		{Start: 1, End: 4, Speaker: "B", Separated: []SeparatedWord{{2, "No!"}}},
		{Start: 1, End: 4, Speaker: "C", Separated: []SeparatedWord{{2, "Right."}}},
	}
	ix := NewSpeakerIndex(turns)
	if ix.separatedWord(2, 2.2, "right") != "C" || len(ix.Concurrent(1, 3)) != 3 {
		t.Fatal("missed third speaker")
	}
	turns[0].Separated = nil
	ix = NewSpeakerIndex(turns)
	if ix.separatedWord(2, 2.2, "right") != "" || len(ix.Concurrent(1, 3)) != 2 {
		t.Fatal("incomplete trio must stay supplementary")
	}
}

func TestSingleReadIsSupplementaryOnly(t *testing.T) {
	ix := NewSpeakerIndex([]Turn{
		{Start: 1, End: 3, Speaker: "A", Separated: []SeparatedWord{{2, "Wait."}}},
		{Start: 1, End: 3, Speaker: "B"},
	})
	if ix.separatedWord(2, 2.2, "Wait") != "" {
		t.Fatal("one stream cannot disambiguate the original mixed audio")
	}
	spans := ix.Concurrent(1, 3)
	if len(spans) != 1 || spans[0].Speaker != "A" || spans[0].Text != "Wait." {
		t.Fatal("single readable stream should remain available as supplementary text")
	}
}

func TestSeparateOnlyCorroboratedWords(t *testing.T) {
	ix := NewSpeakerIndex([]Turn{
		{Start: 1, End: 5, Speaker: "A", Separated: []SeparatedWord{{2, "Wait."}, {3, "Yeah"}}},
		{Start: 1, End: 5, Speaker: "B", Separated: []SeparatedWord{{2, "Why?"}, {3.1, "Yeah."}}},
	})
	if ix.separatedWord(2, 2.3, "WAIT") != "A" || ix.separatedWord(2.05, 2.3, "why") != "B" ||
		ix.separatedWord(3, 3.3, "Yeah") != "" || ix.separatedWord(3, 3.2, "Wait") != "" || ix.separatedWord(.9, 1.5, "why") != "" {
		t.Fatal("ambiguous or unsupported word attributed")
	}
	if len(ix.Concurrent(1.5, 2.8)) != 2 || len(ix.Concurrent(3.5, 5.5)) != 0 {
		t.Fatal("separated speech leaked between cues")
	}
}
