package templates

import (
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/clipcoverage"
)

func TestEpisodeCoverageTimeline(t *testing.T) {
	e := &clipcoverage.Episode{Duration: 500, UncoveredPct: 80, Uncovered: [][2]float64{{100, 500}},
		Blocks: []clipcoverage.Block{
			{Start: 0, End: 10, Kind: "ad_read"}, {Start: 10, End: 30, Kind: "dropped", Reason: "<script>unsafe</script>"}, {Start: 30, End: 100, Kind: "published"},
		}}
	var b strings.Builder
	if err := EpisodeCoverage(e).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	for _, needle := range []string{"80.0% untouched", "Ad read", "Dropped", "Published", "Jump to untouched footage", "100.000000", "400.000000", "1:40", "8:20", "&lt;script&gt;"} {
		if !strings.Contains(html, needle) {
			t.Errorf("missing %q in %s", needle, html)
		}
	}
	if strings.Contains(html, "<script>") {
		t.Error("unescaped review note")
	}
}
