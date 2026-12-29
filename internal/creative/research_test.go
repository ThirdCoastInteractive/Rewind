package creative

import (
	"context"
	"testing"

	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestRecurringPhrasesAcrossEpisodes(t *testing.T) {
	index := phraseIndex{}
	for i := 0; i < 10; i++ {
		index.add("Only one episode", 0)
	}
	if len(index.rank()) != 0 {
		t.Fatal("one episode cannot create a recurring phrase")
	}
	index.add("Whoa, buddy!", 0)
	index.add("Whoa buddy.", 1)
	index.add("It's done, it's over.", 2)
	index.add("It’s done, it’s over!", 3)
	index.add("It’s done, it’s over!", 4)
	index.add("I am ready", 4)
	index.add("You are the", 4)
	index.add("You are the", 3)
	ranked := index.rank()
	if len(ranked) != 2 || ranked[0].Phrase != "it's done it's over" || ranked[0].Episodes != 3 || ranked[1].Phrase != "whoa buddy" || ranked[1].Episodes != 2 {
		t.Errorf("distinct episode counts and fragment suppression: %#v", ranked)
	}
	if _, err := catchphrases(context.Background(), Service{}, Project{}, map[string]any{}); err == nil {
		t.Fatal("creator required")
	}
}

func TestPerformanceEvidence(t *testing.T) {
	ep := phraseEpisode{row: &db.CreativeCreatorEpisodesRow{Title: "Fixture"}, cues: []censor.RichCue{{Text: "Setup"}, {Text: "A good laugh", Start: 1, End: 3}, {Text: "Payoff"}}}
	state := speakeridentity.State{Turns: []analysistimeline.Turn{{Start: 1, End: 3, Speaker: "s1"}, {Start: 2, End: 2.5, Speaker: "s2"}}, Identities: map[string]speakeridentity.Identity{"s1": {DisplayName: "Host", WikiURL: "/wiki/host"}}}
	item := phrasePerformance(ep, 1, "good laugh", state)
	if item.Data["speakers"] != 2 || item.Data["speaker"] != "Host" || item.Data["wiki_url"] != "/wiki/host" || item.Data["before"] != "Setup" || item.Data["after"] != "Payoff" || item.Data["start_us"] != int64(1e6) {
		t.Errorf("attribution: %#v", item)
	}
	r := audioReport{Mastering: audioMaster{Peak: -3}, Energy: []energyPoint{{DB: -18, Brightness: .2, Tension: .8}}}
	clean := map[string]any{"score": 1, "speakers": 1}
	overlapping := map[string]any{"score": 1, "speakers": 2}
	clipped := map[string]any{"score": 1, "speakers": 1}
	music := map[string]any{"score": 1, "speakers": 1}
	scorePerformance(clean, r, -1)
	scorePerformance(overlapping, r, -1)
	scorePerformance(music, r, .95)
	r.Mastering.Clipped = 3
	scorePerformance(clipped, r, -1)
	for _, d := range []map[string]any{overlapping, music, clipped} {
		if vnum(d, "score") >= vnum(clean, "score") {
			t.Errorf("expected penalty: %#v, %#v", d, clean)
		}
	}
	if _, ok := clean["music_score"]; ok {
		t.Fatal("missing evidence recorded as music absence")
	}
}
