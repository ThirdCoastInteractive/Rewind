package stitch

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestStyleTeaserCaptionsKeepsVerifiedWordBoundsAndSources(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{
		ID: "cap", SegmentID: "a", Text: "one two three four five six", Language: "en",
		StartUS: 1_000_000, EndUS: 7_000_000, Words: []Word{
			{Text: "one", StartUS: 1_000_000, EndUS: 2_000_000}, {Text: "two", StartUS: 2_000_000, EndUS: 3_000_000},
			{Text: "three", StartUS: 3_000_000, EndUS: 4_000_000}, {Text: "four", StartUS: 4_000_000, EndUS: 5_000_000},
			{Text: "five", StartUS: 5_000_000, EndUS: 6_000_000}, {Text: "six", StartUS: 6_000_000, EndUS: 7_000_000},
		}, Alignment: "valid", SourceVideoID: "video", SourceStartUS: 11_000_000, SourceEndUS: 17_000_000,
	}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Style: "bold", MaxCharsPerLine: 10, MaxLines: 1, MaxPhraseChars: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Captions) < 3 || len(r.DeleteIDs) != 1 || r.DeleteIDs[0] != "cap" {
		t.Fatalf("expected deterministic phrase split: %#v", r)
	}
	for _, c := range r.Captions {
		if c.Alignment != "valid" || len(c.Words) == 0 || c.StartUS < 1_000_000 || c.EndUS > 7_000_000 {
			t.Fatalf("invalid phrase timing: %#v", c)
		}
		for _, w := range c.Words {
			if w.StartUS < c.StartUS || w.EndUS > c.EndUS || w.EndUS <= w.StartUS {
				t.Fatalf("word escaped phrase: %#v", c)
			}
		}
		if c.SourceVideoID != "video" || c.SourceStartUS < 11_000_000 || c.SourceEndUS > 17_000_000 {
			t.Fatalf("source mapping lost: %#v", c)
		}
		for _, line := range strings.Split(c.Text, "\n") {
			if len([]rune(line)) > 10 {
				t.Fatalf("line too long: %q", line)
			}
		}
	}
}

func TestStyleTeaserCaptionsChunksVerifiedAndEstimatedWords(t *testing.T) {
	words := []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve", "thirteen", "fourteen", "fifteen"}
	text := strings.Join(words, " ")
	for _, aligned := range []bool{true, false} {
		t.Run(fmt.Sprintf("aligned_%v", aligned), func(t *testing.T) {
			d := baseDoc()
			d.Width, d.Height = 1080, 1920
			c := Caption{ID: "cap", SegmentID: "a", Text: text, StartUS: 0, EndUS: 6_000_000, Alignment: "unaligned"}
			if aligned {
				c.Alignment = "valid"
				for i, w := range words {
					c.Words = append(c.Words, Word{Text: w, StartUS: int64(i) * 400_000, EndUS: int64(i+1) * 400_000})
				}
			}
			d.Captions = []Caption{c}
			result, err := StyleTeaserCaptions(d, TeaserCaptionOptions{ChunkWords: 2, MaxLines: 1, Uppercase: boolPtr(true)})
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Captions) < 7 {
				t.Fatalf("expected at least 7 chunks, got %d", len(result.Captions))
			}
			cursor := int64(0)
			for _, got := range result.Captions {
				if n := len(strings.Fields(got.Text)); n > 2 || n == 0 {
					t.Fatalf("chunk has %d words: %q", n, got.Text)
				}
				if got.StartUS != cursor {
					t.Fatalf("noncontiguous chunk start %d, want %d", got.StartUS, cursor)
				}
				if got.EndUS <= got.StartUS {
					t.Fatalf("invalid chunk range: %+v", got)
				}
				if aligned && got.Alignment != "valid" {
					t.Fatalf("aligned chunk lost evidence: %+v", got)
				}
				if !aligned && got.Alignment != "estimated" {
					t.Fatalf("fallback chunk not marked estimated: %+v", got)
				}
				if got.Text != strings.ToUpper(got.Text) {
					t.Fatalf("uppercase style was not applied: %q", got.Text)
				}
				if got.Style.MaxLines != 1 || got.Style.MaxCharsPerLine <= 0 || got.Style.ChunkWords != 2 {
					t.Fatalf("limits were not persisted: %+v", got.Style)
				}
				if !aligned && got.SourceEndUS-got.SourceStartUS >= c.EndUS-c.StartUS {
					t.Fatalf("estimated chunk retained full source bounds: %+v", got)
				}
				cursor = got.EndUS
			}
			if cursor != 6_000_000 {
				t.Fatalf("chunks end at %d", cursor)
			}
		})
	}
}

func TestStyleTeaserCaptionRejectsImpossibleEstimatedChunks(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "short", SegmentID: "a", Text: "one two three", StartUS: 0, EndUS: 2, Alignment: "unaligned"}}
	if _, err := StyleTeaserCaptions(d, TeaserCaptionOptions{ChunkWords: 1}); err == nil || !strings.Contains(err.Error(), "too short") {
		t.Fatalf("expected positive-interval error, got %v", err)
	}
}

func boolPtr(v bool) *bool { return &v }

func TestCaptionStyleValidationAndFontErrors(t *testing.T) {
	if err := ValidateCaptionStyle(CaptionStyle{Animation: "wobble"}); err == nil || !strings.Contains(err.Error(), "animation") {
		t.Fatalf("expected useful animation error, got %v", err)
	}
	if err := ValidateCaptionStyle(CaptionStyle{HighlightMode: "box", Animation: "pop"}); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("expected box/animation geometry error, got %v", err)
	}
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "c", SegmentID: "a", Text: "hello", StartUS: 0, EndUS: 1_000_000}}
	_, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Font: "ZZNotAFont"})
	if err == nil || !strings.Contains(err.Error(), `unknown font "ZZNotAFont"; available:`) {
		t.Fatalf("expected explicit unknown font error, got %v", err)
	}
}

func TestCaptionFontValidationIsMutationScoped(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "legacy", SegmentID: "a", Text: "old", StartUS: 0, EndUS: 1_000_000, Style: CaptionStyle{Font: "Removed Family"}}}
	if err := Validate(d); err != nil {
		t.Fatalf("legacy document should remain loadable: %v", err)
	}
	c := Caption{ID: "new", SegmentID: "a", Text: "new", StartUS: 0, EndUS: 1_000_000, Style: CaptionStyle{Font: "ZZNotAFont"}}
	if _, _, err := Apply(baseDoc(), []Operation{{Type: "upsert_caption", Caption: &c}}); err == nil || !strings.Contains(err.Error(), "unknown font") {
		t.Fatalf("expected upsert font error, got %v", err)
	}
	s := Settings{CaptionFont: "ZZNotAFont"}
	if _, _, err := Apply(baseDoc(), []Operation{{Type: "set_settings", Settings: &s}}); err == nil || !strings.Contains(err.Error(), "unknown font") {
		t.Fatalf("expected settings font error, got %v", err)
	}
}

func TestStyleTeaserCaptionsUnalignedDoesNotInventWords(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "これは非常に長い字幕テキストです", StartUS: 1, EndUS: 2, Alignment: "unaligned", SourceVideoID: "v", SourceStartUS: 10, SourceEndUS: 20}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Style: "karaoke", MaxCharsPerLine: 4, MaxLines: 2})
	if err != nil {
		t.Fatal(err)
	}
	c := r.Captions[0]
	if c.Words != nil || c.Alignment != "unaligned" || c.StartUS != 1 || c.EndUS != 2 {
		t.Fatalf("unaligned caption changed timing/alignment: %#v", c)
	}
	if c.Style.WordHighlight {
		t.Fatal("karaoke invented word highlighting")
	}
	if len(r.Warnings) < 2 || !strings.Contains(strings.Join(r.Warnings, " "), "needs alignment") {
		t.Fatalf("missing alignment warning: %#v", r.Warnings)
	}
	for _, line := range strings.Split(c.Text, "\n") {
		if len([]rune(line)) > 4 {
			t.Fatalf("non-Latin line too long: %q", line)
		}
	}
}

func TestStyleTeaserCaptionsUsesPortraitPixelPlacement(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "hello", StartUS: 1, EndUS: 2, Alignment: "unaligned"}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Margins: TeaserCaptionMargins{Left: .1, Right: .1, Top: .05, Bottom: .15}})
	if err != nil {
		t.Fatal(err)
	}
	s := r.Captions[0].Style
	if s.FontSize < 24 || s.X != 540 || s.Y != 1632 || !s.SafeArea {
		t.Fatalf("unexpected 9:16 style placement: %#v", s)
	}
}

func TestStyleTeaserCaptionsKaraokeUsesSingleLinePhrases(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "one two three four", StartUS: 1_000_000, EndUS: 5_000_000, Alignment: "valid", Words: []Word{
		{Text: "one", StartUS: 1_000_000, EndUS: 2_000_000}, {Text: "two", StartUS: 2_000_000, EndUS: 3_000_000},
		{Text: "three", StartUS: 3_000_000, EndUS: 4_000_000}, {Text: "four", StartUS: 4_000_000, EndUS: 5_000_000},
	}}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Style: "karaoke", MaxCharsPerLine: 8, MaxLines: 2, MaxPhraseChars: 32})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Captions) != 3 {
		t.Fatalf("karaoke ignored single-line grouping: %#v", r.Captions)
	}
	for _, c := range r.Captions {
		if !c.Style.WordHighlight || strings.Contains(c.Text, "\n") {
			t.Fatalf("karaoke phrase rendered across lines: %#v", c)
		}
		if len([]rune(c.Text)) > 8 {
			t.Fatalf("karaoke phrase exceeds line bound: %q", c.Text)
		}
	}
}

func TestTeaserCaptionOperationsAreStable(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "hello", StartUS: 1, EndUS: 2}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ops := TeaserCaptionOperations(r)
	if len(ops) != 1 || ops[0].Type != "upsert_caption" || ops[0].Caption.ID != "cap" {
		t.Fatalf("unexpected operations: %#v", ops)
	}
}

func TestTeaserCaptionOperationsPreserveTimingLinksWhenSplitting(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "one two three four", StartUS: 1_000_000, EndUS: 5_000_000, Alignment: "valid", SourceVideoID: "video", SourceStartUS: 1_000_000, SourceEndUS: 5_000_000, Words: []Word{{Text: "one", StartUS: 1_000_000, EndUS: 2_000_000}, {Text: "two", StartUS: 2_000_000, EndUS: 3_000_000}, {Text: "three", StartUS: 3_000_000, EndUS: 4_000_000}, {Text: "four", StartUS: 4_000_000, EndUS: 5_000_000}}}}
	d.TimingLinks = []Group{{ID: "link", Members: []string{"cap", "b"}}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{MaxCharsPerLine: 8, MaxLines: 1, MaxPhraseChars: 8})
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := Apply(d, TeaserCaptionOperationsForDocument(d, r))
	if err != nil {
		t.Fatal(err)
	}
	if len(n.TimingLinks) != 1 || !contains(n.TimingLinks[0].Members, "b") || len(n.TimingLinks[0].Members) != len(r.Captions)+1 {
		t.Fatalf("timing link was not rebuilt: %#v", n.TimingLinks)
	}
}

func TestApplyTeaserCaptionAliasExpandsWithTimingGroupMembers(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "one two three four", StartUS: 1_000_000, EndUS: 5_000_000, Alignment: "unaligned"}}
	d.TimingLinks = []Group{{ID: "link", Members: []string{"cap", "b"}}}
	maxLines := 1
	got, changed, err := Apply(d, []Operation{{Type: "teaser_caption", TeaserCaption: &TeaserCaptionOptions{MaxCharsPerLine: 8, MaxLines: maxLines}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Captions) < 2 {
		t.Fatalf("expected caption expansion, got %d captions", len(got.Captions))
	}
	if !contains(changed, "cap") || !contains(changed, "link") {
		t.Fatalf("changed ids omit source caption or timing group: %v", changed)
	}
	if len(got.TimingLinks) != 1 {
		t.Fatalf("timing link lost: %+v", got.TimingLinks)
	}
	members := map[string]bool{}
	for _, id := range got.TimingLinks[0].Members {
		members[id] = true
	}
	if !members["b"] || members["cap"] || len(members) != len(got.Captions)+1 {
		t.Fatalf("expanded captions are not all linked with b: members=%v captions=%+v", got.TimingLinks[0].Members, got.Captions)
	}
}

func TestTeaserCaptionOperationsRebuildMultiCueTimingGroup(t *testing.T) {
	for _, cueCount := range []int{1, 2, 10} {
		for _, split := range []bool{false, true} {
			t.Run(strconv.Itoa(cueCount)+"_cues_split_"+strconv.FormatBool(split), func(t *testing.T) {
				d := baseDoc()
				d.Width, d.Height = 1080, 1920
				d.Captions = nil
				members := []string{"a", "b"}
				for i := 0; i < cueCount; i++ {
					id := "cue" + strconv.Itoa(i)
					text := "short"
					if split {
						text = "one two three four"
					}
					start := int64(1_000_000 + i*100_000)
					d.Captions = append(d.Captions, Caption{ID: id, SegmentID: "a", Text: text, StartUS: start, EndUS: start + 50_000, Alignment: "unaligned"})
					members = append(members, id)
				}
				d.TimingLinks = []Group{{ID: "captions", Members: members}}
				r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{MaxCharsPerLine: 5, MaxLines: 1, MaxPhraseChars: 5})
				if err != nil {
					t.Fatal(err)
				}
				n, _, err := Apply(d, TeaserCaptionOperationsForDocument(d, r))
				if err != nil {
					t.Fatal(err)
				}
				if err := Validate(n); err != nil {
					t.Fatal(err)
				}
				if split {
					want := map[string]bool{"a": true, "b": true}
					for _, c := range r.Captions {
						want[c.ID] = true
					}
					got := n.TimingLinks[0].Members
					if len(got) != len(want) {
						t.Fatalf("group has stale or missing members: %#v; want %#v", got, want)
					}
					for _, id := range got {
						if !want[id] {
							t.Fatalf("unexpected group member %q in %#v", id, got)
						}
					}
				} else if len(n.TimingLinks[0].Members) != cueCount+2 {
					t.Fatalf("unchanged cues lost from group: %#v", n.TimingLinks[0])
				}
			})
		}
	}
}

func TestTeaserCaptionOperationsUnlinkGroupAfterUnreplacedDelete(t *testing.T) {
	d := baseDoc()
	d.TimingLinks = []Group{{ID: "only-caption", Members: []string{"a", "c"}}}
	formatted := TeaserCaptionResult{DeleteIDs: []string{"c"}}
	ops := TeaserCaptionOperationsForDocument(d, formatted)
	if len(ops) != 2 || ops[1].Type != "unlink_timing" || ops[1].Group.ID != "only-caption" {
		t.Fatalf("expected deleted single-caption group to be unlinked: %#v", ops)
	}
	n, _, err := Apply(d, ops)
	if err != nil {
		t.Fatal(err)
	}
	if len(n.TimingLinks) != 0 {
		t.Fatalf("single-member timing group remained: %#v", n.TimingLinks)
	}
}

func TestSelectVerifiedImportWordsClipsBoundaryWords(t *testing.T) {
	c := sourceImportCue{Start: 1, End: 5, Text: "one two three four", Words: []sourceImportWord{
		{Text: "one", Start: f64ptr(1), End: f64ptr(2)},
		{Text: "two", Start: f64ptr(2), End: f64ptr(3)},
		{Text: "three", Start: f64ptr(3), End: f64ptr(4)},
		{Text: "four", Start: f64ptr(4), End: f64ptr(5)},
	}}
	words, ok := selectVerifiedImportWords(c, 2_000_000, 4_000_000)
	if !ok || len(words) != 2 || words[0].Text != "two" || words[1].Text != "three" {
		t.Fatalf("boundary words were not filtered: ok=%v words=%#v", ok, words)
	}
	if *words[0].Start != 2 || *words[1].End != 4 {
		t.Fatalf("selected word timing was clipped or changed: %#v", words)
	}
}

func TestVerifiedCaptionWordsRejectsTextMismatch(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "one two", StartUS: 1, EndUS: 3, Alignment: "valid", Words: []Word{
		{Text: "one", StartUS: 1, EndUS: 2}, {Text: "different", StartUS: 2, EndUS: 3},
	}}}
	if verifiedCaptionWords(d.Captions[0]) {
		t.Fatal("mismatched word text was accepted as verified")
	}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Style: "karaoke"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Captions) != 1 || r.Captions[0].Words != nil || r.Captions[0].Alignment != "unaligned" || r.Captions[0].Text != "one two" {
		t.Fatalf("mismatched words were used for aligned output: %#v", r.Captions)
	}
}

func TestStyleTeaserCaptionsDefaultWrapFitsCanvas(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	text := strings.Repeat("a", 120)
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: text, StartUS: 1_000_000, EndUS: 2_000_000, Alignment: "unaligned"}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Captions) < 2 {
		t.Fatalf("default style did not enforce max_lines: %#v", r.Captions)
	}
	c := r.Captions[0]
	if c.StartUS != 1_000_000 || r.Captions[len(r.Captions)-1].EndUS != 2_000_000 {
		t.Fatalf("cue timing changed: %#v", c)
	}
	if CaptionLineOverflows(d.Width, d.Height, c.Style, c.Text) {
		t.Fatalf("styled caption overflows: %q y=%v size=%v", c.Text, c.Style.Y, c.Style.FontSize)
	}
	budget := TeaserCaptionRuneBudget(d.Width, c.Style.FontSize, r.Margins.Left, r.Margins.Right)
	if budget < 18 || budget > 24 {
		t.Fatalf("rune budget = %d, want about 20", budget)
	}
	for _, line := range strings.Split(c.Text, "\n") {
		if len([]rune(line)) > budget {
			t.Fatalf("line longer than budget %d: %q", budget, line)
		}
	}
	if CaptionLineOverflows(d.Width, d.Height, c.Style, strings.Repeat("a", budget)) {
		t.Fatalf("a line of %d runes still overflows", budget)
	}
	if !CaptionLineOverflows(d.Width, d.Height, c.Style, strings.Repeat("a", 32)) {
		t.Fatal("the old 32-rune default should still overflow")
	}
}

func TestStyleTeaserCaptionsClampsExplicitLineLength(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: strings.Repeat("a", 80), StartUS: 1, EndUS: 2, Alignment: "unaligned"}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{MaxCharsPerLine: 40, MaxLines: 2, MaxPhraseChars: 80})
	if err != nil {
		t.Fatal(err)
	}
	budget := TeaserCaptionRuneBudget(d.Width, r.Captions[0].Style.FontSize, r.Margins.Left, r.Margins.Right)
	want := "wrapped to " + strconv.Itoa(budget) + " characters so the line fits the canvas"
	if !strings.Contains(strings.Join(r.Warnings, "\n"), want) {
		t.Fatalf("warnings %#v, want %q", r.Warnings, want)
	}
	for _, line := range strings.Split(r.Captions[0].Text, "\n") {
		if len([]rune(line)) > budget {
			t.Fatalf("clamped line too long: %q", line)
		}
	}
}

func TestStyleTeaserCaptionsTwoPaneLandsOnSeam(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Segments[0].Layout = &TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Crops: []TeaserCrop{
		{Width: 1, Height: .5},
		{Y: .5, Width: 1, Height: .5},
	}}
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "hello", StartUS: 1, EndUS: 2, Alignment: "unaligned"}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Style: "bold"})
	if err != nil {
		t.Fatal(err)
	}
	s := r.Captions[0].Style
	if s.X != 540 || s.Y != 960 {
		t.Fatalf("two-pane anchor = (%v,%v), want seam (540,960)", s.X, s.Y)
	}
	if !s.Bold || s.OutlineColor != "#000000" || s.OutlineWidth != 8 {
		t.Fatalf("bold outline: %#v", s)
	}
}

func TestStyleTeaserCaptionsSinglePaneKeepsLowerThird(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Segments[0].Layout = &TeaserLayout{Mode: TeaserLayoutSingleSpeaker, Crops: []TeaserCrop{{Width: 1, Height: 1}}}
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "hello", StartUS: 1, EndUS: 2}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := r.Captions[0].Style
	if s.Y < 1600 || s.Y > 1800 || s.X < 500 || s.X > 580 {
		t.Fatalf("single pane left the lower third: %#v", s)
	}
}

func TestStyleTeaserCaptionsExplicitMarginStillHonoredOnTwoPane(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Segments[0].Layout = &TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Crops: []TeaserCrop{
		{Width: 1, Height: .5},
		{Y: .5, Width: 1, Height: .5},
	}}
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "hello", StartUS: 1, EndUS: 2}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Margins: TeaserCaptionMargins{Left: .1, Right: .1, Top: .05, Bottom: .15}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Captions[0].Style.Y == 960 {
		t.Fatal("explicit lower margin was replaced by the seam")
	}
}

func TestStyleTeaserCaptionsOutlinedStaysOutline(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "hello", StartUS: 1, EndUS: 2}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Style: "outlined"})
	if err != nil {
		t.Fatal(err)
	}
	s := r.Captions[0].Style
	if s.Bold || s.WordHighlight || s.OutlineColor != "#000000" || s.OutlineWidth < 2 {
		t.Fatalf("outlined preset: %#v", s)
	}
}

func TestStyleTeaserCaptionsKaraokeKeepsBoldHighlightAndOutline(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{
		ID: "cap", SegmentID: "a", Text: "hello", StartUS: 1_000_000, EndUS: 2_000_000, Alignment: "valid",
		Words: []Word{{Text: "hello", StartUS: 1_000_000, EndUS: 2_000_000}},
	}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Style: "karaoke"})
	if err != nil {
		t.Fatal(err)
	}
	s := r.Captions[0].Style
	if !s.Bold || !s.WordHighlight || s.HighlightColor != "#ffd166" || s.OutlineColor != "#000000" || s.OutlineWidth != 8 {
		t.Fatalf("karaoke preset: %#v", s)
	}
}

func f64ptr(v float64) *float64 { return &v }

func TestTeaserCaptionExplicitStyleOverridesPreset(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "Hello", StartUS: 1000000, EndUS: 2000000}}
	size, outline, bold := 64.0, 6.0, false
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Style: "bold", Font: "Tomorrow", FontSize: &size, Bold: &bold, OutlineWidth: &outline, OutlineColor: "#123456"})
	if err != nil {
		t.Fatal(err)
	}
	s := r.Captions[0].Style
	if s.Font != "Tomorrow" || s.FontSize != 64 || s.Bold || s.OutlineWidth != 6 || s.OutlineColor != "#123456" {
		t.Fatalf("overrides lost: %+v", s)
	}
	for _, bad := range []TeaserCaptionOptions{{FontSize: func() *float64 { v := 0.0; return &v }()}, {OutlineWidth: func() *float64 { v := -1.0; return &v }()}, {OutlineColor: "black"}} {
		if ValidateTeaserCaptionOptions(bad) == nil {
			t.Fatalf("accepted invalid style: %+v", bad)
		}
	}
}

func TestUnalignedTeaserMaxLinesSplitsWithoutClaimingWordAlignment(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	text := "one two three four five six seven eight nine ten eleven twelve thirteen fourteen"
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: text, StartUS: 1000000, EndUS: 7000000, SourceVideoID: "video", SourceStartUS: 11000000, SourceEndUS: 17000000, Alignment: "unaligned"}}
	d.TimingLinks = []Group{{ID: "link", Members: []string{"cap", "b"}}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{MaxCharsPerLine: 10, MaxLines: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Captions) < 2 {
		t.Fatal("caption was not split")
	}
	last := int64(1000000)
	var phrases []string
	for _, c := range r.Captions {
		if strings.Count(c.Text, "\n") >= 2 || c.StartUS != last || c.EndUS <= c.StartUS || c.Alignment != "unaligned" || len(c.Words) != 0 || c.SourceStartUS != 11000000 || c.SourceEndUS != 17000000 {
			t.Fatalf("invalid bounded phrase: %+v", c)
		}
		phrases = append(phrases, strings.Join(strings.Fields(c.Text), " "))
		last = c.EndUS
	}
	if last != 7000000 || strings.Join(phrases, " ") != text {
		t.Fatalf("text or cue bounds lost: %+v", r.Captions)
	}
	next, _, err := Apply(d, TeaserCaptionOperationsForDocument(d, r))
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Captions) != len(r.Captions) || len(next.TimingLinks) != 1 || len(next.TimingLinks[0].Members) != len(r.Captions)+1 {
		t.Fatalf("split/link replacement failed: %+v", next.TimingLinks)
	}
}

func TestCaptionAlignmentOperationsQueueEstimatedChunksOnApply(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	text := "one two three four five six seven eight nine ten eleven twelve"
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: text, StartUS: 1_000_000, EndUS: 7_000_000, SourceVideoID: "video", SourceStartUS: 11_000_000, SourceEndUS: 17_000_000, Alignment: "unaligned"}}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{ChunkWords: 2})
	if err != nil {
		t.Fatal(err)
	}
	ops := append(TeaserCaptionOperationsForDocument(d, r), CaptionAlignmentOperations(r, TeaserCaptionOptions{ChunkWords: 2})...)
	queued := 0
	for _, op := range ops {
		if op.Type == "request_alignment" {
			queued++
			if op.ModelVersion != "whisperx" || op.Language != "en" {
				t.Fatalf("alignment settings: %+v", op)
			}
		}
	}
	if queued != len(r.Captions) {
		t.Fatalf("queued %d alignments for %d chunks", queued, len(r.Captions))
	}
	updated, _, err := Apply(d, ops)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range updated.Captions {
		if c.Alignment != "pending" || c.AlignmentKey == "" {
			t.Fatalf("chunk not marked pending: %+v", c)
		}
	}
}

func TestStyleTeaserCaptionsDoesNotShareReplacementAcrossSpeakerGroups(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	// Speaker B already owns the id the next split of speaker A's cue would mint.
	shared := teaserPhraseID("capA", 1)
	d.Captions = []Caption{
		{ID: "capA", SegmentID: "a", Text: "one two three four", StartUS: 1_000_000, EndUS: 5_000_000, Alignment: "unaligned"},
		{ID: shared, SegmentID: "b", Text: "hello", StartUS: 11_000_000, EndUS: 12_000_000, Alignment: "unaligned"},
	}
	d.TimingLinks = []Group{
		{ID: "speaker-a", Members: []string{"a", "capA"}},
		{ID: "speaker-b", Members: []string{"b", shared}},
	}
	if err := Validate(d); err != nil {
		t.Fatal(err)
	}
	got, _, err := Apply(d, []Operation{{Type: "style_teaser_captions", TeaserCaption: &TeaserCaptionOptions{MaxCharsPerLine: 8, MaxLines: 1, MaxPhraseChars: 8}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(got); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, g := range got.TimingLinks {
		for _, id := range g.Members {
			if prev, ok := seen[id]; ok {
				t.Fatalf("member %q is in %q and %q: %#v", id, prev, g.ID, got.TimingLinks)
			}
			seen[id] = g.ID
		}
	}
	if seen[shared] != "speaker-b" {
		t.Fatalf("speaker B lost its cue: %#v", got.TimingLinks)
	}
	var kept bool
	for _, c := range got.Captions {
		if c.ID == shared && c.Text == "hello" && c.SegmentID == "b" {
			kept = true
		}
		if c.ID == "capA" {
			t.Fatalf("replaced cue was kept: %#v", c)
		}
	}
	if !kept {
		t.Fatalf("speaker B cue was overwritten: %#v", got.Captions)
	}
	if seen["a"] != "speaker-a" || seen["b"] != "speaker-b" {
		t.Fatalf("speaker segments moved groups: %#v", got.TimingLinks)
	}
	dup := baseDoc()
	dup.TimingLinks = []Group{{ID: "g1", Members: []string{"a", "c"}}, {ID: "g2", Members: []string{"b", "c"}}}
	if err := Validate(dup); err == nil || !strings.Contains(err.Error(), `member "c" belongs to multiple groups "g1" and "g2"`) {
		t.Fatalf("Validate error = %v", err)
	}
}

func TestStyleTeaserCaptionsCanRebuildMultipleSpeakerGroups(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{
		{ID: "short-a", SegmentID: "a", Text: "one two three four", StartUS: 1_000_000, EndUS: 5_000_000, Alignment: "unaligned"},
		{ID: "short-b", SegmentID: "b", Text: "five six seven eight", StartUS: 11_000_000, EndUS: 15_000_000, Alignment: "unaligned"},
	}
	d.TimingLinks = []Group{
		{ID: "speaker-a", Members: []string{"a", "short-a"}},
		{ID: "speaker-b", Members: []string{"b", "short-b"}},
	}
	if err := Validate(d); err != nil {
		t.Fatal(err)
	}
	got, _, err := Apply(d, []Operation{{Type: "style_teaser_captions", TeaserCaption: &TeaserCaptionOptions{MaxCharsPerLine: 8, MaxLines: 1, MaxPhraseChars: 8}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(got); err != nil {
		t.Fatalf("styled document with multiple rebuilt groups is invalid: %v; groups=%#v", err, got.TimingLinks)
	}
	for _, id := range []string{"speaker-a", "speaker-b"} {
		var found bool
		for _, group := range got.TimingLinks {
			if group.ID == id && len(group.Members) >= 3 {
				found = true
			}
		}
		if !found {
			t.Fatalf("group %q did not keep its segment and split captions: %#v", id, got.TimingLinks)
		}
	}
}

func TestImportCaptionsThenRepeatedTeaserStyleKeepsGroupsValid(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = nil
	d.TimingLinks = nil
	imports := []Operation{
		{Type: "import_captions", TargetID: "a", Language: "en", Captions: []Caption{{ID: "import-a", Text: "one two three four", StartUS: 1_000_000, EndUS: 5_000_000}}},
		{Type: "import_captions", TargetID: "b", Language: "en", Captions: []Caption{{ID: "import-b", Text: "five six seven eight", StartUS: 11_000_000, EndUS: 15_000_000}}},
	}
	working, _, err := Apply(d, imports)
	if err != nil {
		t.Fatal(err)
	}
	style := Operation{Type: "style_teaser_captions", TeaserCaption: &TeaserCaptionOptions{MaxCharsPerLine: 8, MaxLines: 1, MaxPhraseChars: 8}}
	for pass := 0; pass < 2; pass++ {
		working, _, err = Apply(working, []Operation{style})
		if err != nil {
			t.Fatalf("style pass %d: %v", pass+1, err)
		}
		if err := Validate(working); err != nil {
			t.Fatalf("style pass %d left invalid groups: %v; %#v", pass+1, err, working.TimingLinks)
		}
	}
}

func TestStyleTeaserCaptionsPreservesPresetStyleDefaults(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions = []Caption{{ID: "cap", SegmentID: "a", Text: "hello", StartUS: 0, EndUS: 1_000_000, Alignment: "valid", Words: []Word{{Text: "hello", StartUS: 0, EndUS: 1_000_000}}}}
	preset := CaptionStyle{Font: "Anton", FontSize: 100, Color: "#ffffff", OutlineColor: "#000000", OutlineWidth: 12, MaxLines: 1, MaxCharsPerLine: 12, WordHighlight: true, HighlightColor: "#FFE600", X: 540, Y: 960, SafeArea: true}
	r, err := StyleTeaserCaptions(d, TeaserCaptionOptions{Style: "basic", PresetStyle: &preset})
	if err != nil {
		t.Fatal(err)
	}
	s := r.Captions[0].Style
	if s.Font != "Anton" || s.FontSize != 100 || s.OutlineWidth != 12 || s.MaxLines != 1 || s.MaxCharsPerLine != 12 || !s.WordHighlight || s.HighlightColor != "#FFE600" || s.X != 540 || s.Y != 960 {
		t.Fatalf("preset styles were not preserved: %+v", s)
	}
}

func TestPreparedCaptionImportAndStyleReplayKeepsGroupIdentity(t *testing.T) {
	d := baseDoc()
	d.Width, d.Height = 1080, 1920
	d.Captions, d.TimingLinks = nil, nil
	imported := []Operation{{Type: "import_captions", TargetID: "a", Language: "en", Group: &Group{ID: "prepared-import"}, Captions: []Caption{{ID: "import-a", Text: "one two three four", StartUS: 1_000_000, EndUS: 5_000_000}}}}
	preview, _, err := Apply(d, imported)
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := StyleTeaserCaptions(preview, TeaserCaptionOptions{MaxCharsPerLine: 8, MaxLines: 1, MaxPhraseChars: 8})
	if err != nil {
		t.Fatal(err)
	}
	ops := append(imported, TeaserCaptionOperationsForDocument(preview, formatted)...)
	got, _, err := Apply(d, ops)
	if err != nil {
		t.Fatalf("replayed import and style: %v", err)
	}
	if len(got.TimingLinks) != 1 || got.TimingLinks[0].ID != "prepared-import" {
		t.Fatalf("unexpected groups: %#v", got.TimingLinks)
	}
	if len(got.Captions) < 2 || !contains(got.TimingLinks[0].Members, "a") {
		t.Fatalf("split captions lost timing link: %#v", got)
	}
}
