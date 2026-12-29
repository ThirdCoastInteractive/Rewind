package encode

import (
	"fmt"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestCompileCanonicalCaptionsFormatsAndEscapes(t *testing.T) {
	d := stitch.Document{Width: 1920, Height: 1080, Captions: []stitch.Caption{{ID: "c", Text: "héllo {world}\nnow", StartUS: 1_250_000, EndUS: 3_500_000, Style: stitch.CaptionStyle{Font: "Noto", FontSize: 42, Color: "#ff0000", OutlineColor: "#001122", OutlineWidth: 2}}}}
	srt, err := CompileCanonicalCaptions(d, "srt", false)
	if err != nil || !strings.Contains(srt, "00:00:01,250 --> 00:00:03,500") || !strings.Contains(srt, "héllo {world}") {
		t.Fatalf("srt=%q err=%v", srt, err)
	}
	vtt, err := CompileCanonicalCaptions(d, "vtt", false)
	if err != nil || !strings.Contains(vtt, "00:00:01.250 --> 00:00:03.500") {
		t.Fatalf("vtt=%q err=%v", vtt, err)
	}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil || !strings.Contains(ass, `\fnNoto`) || !strings.Contains(ass, `\{world\}`) || !strings.Contains(ass, "0:00:01.25") {
		t.Fatalf("ass=%q err=%v", ass, err)
	}
}

func TestCompileCanonicalCaptionsFallsBackToSettingsFont(t *testing.T) {
	d := stitch.Document{
		Width: 1920, Height: 1080,
		Settings: stitch.Settings{CaptionFont: "Bebas Neue"},
		Captions: []stitch.Caption{{ID: "c", Text: "hi", StartUS: 0, EndUS: 1_000_000}},
	}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil || !strings.Contains(ass, "Style: Default,Bebas Neue,") || !strings.Contains(ass, `\fnBebas Neue`) {
		t.Fatalf("ass=%q err=%v", ass, err)
	}
}

func TestCompileCanonicalCaptionsHonorsZeroOutlineForBoldText(t *testing.T) {
	style := stitch.CaptionStyle{Font: "Tomorrow", Bold: true, OutlineWidth: 0, X: 540, Y: 1728, SafeArea: true}
	d := stitch.Document{Width: 1080, Height: 1920, Captions: []stitch.Caption{{
		ID: "c", Text: "hello", StartUS: 0, EndUS: 1_000_000, Style: style,
	}}}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ass, `\bord0`) || strings.Contains(ass, `\bord8`) {
		t.Fatalf("zero outline must disable ASS default stroke: %s", ass)
	}
	if !strings.Contains(ass, `\an2`) || strings.Contains(ass, `\an5`) {
		t.Fatalf("lower caption should stay bottom-aligned: %s", ass)
	}
	if d.Captions[0].Style.OutlineWidth != 0 || d.Captions[0].Style.OutlineColor != "" {
		t.Fatal("compile changed the stored outline")
	}
}

func TestCompileCanonicalCaptionsSeamUsesCenterAlignment(t *testing.T) {
	d := stitch.Document{Width: 1080, Height: 1920, Captions: []stitch.Caption{{
		ID: "c", Text: "hello", StartUS: 0, EndUS: 1_000_000,
		Style: stitch.CaptionStyle{Bold: true, X: 540, Y: 960, SafeArea: true},
	}}}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil || !strings.Contains(ass, `\an5`) || strings.Contains(ass, `\an2`) {
		t.Fatalf("ass=%s err=%v", ass, err)
	}
	if !strings.Contains(ass, `\bord0`) || strings.Contains(ass, `\bord8`) {
		t.Fatalf("zero-width seam bold caption gained an implicit border: %s", ass)
	}
}

func TestCompileCanonicalCaptionsHonorsExplicitOriginPosition(t *testing.T) {
	d := stitch.Document{Width: 100, Height: 100, Captions: []stitch.Caption{{
		ID: "origin", Text: "origin", StartUS: 0, EndUS: 1_000_000,
		Style: stitch.CaptionStyle{PositionSet: true, X: 0, Y: 0, OutlineWidth: 0},
	}}}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil || !strings.Contains(ass, `\pos(0,0)`) || strings.Contains(ass, `\pos(50,52)`) {
		t.Fatalf("explicit origin position was defaulted: %s err=%v", ass, err)
	}
}

func TestCompileCanonicalCaptionsKeepsExplicitOutline(t *testing.T) {
	d := stitch.Document{Width: 1080, Height: 1920, Captions: []stitch.Caption{{
		ID: "c", Text: "hello", StartUS: 0, EndUS: 1_000_000,
		Style: stitch.CaptionStyle{Bold: true, OutlineWidth: 2, OutlineColor: "#001122", X: 540, Y: 1728},
	}}}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil || !strings.Contains(ass, `\bord2`) || strings.Contains(ass, `\bord8`) || !strings.Contains(ass, `\3c&H00221100`) {
		t.Fatalf("ass=%s err=%v", ass, err)
	}
}

func TestCompileCanonicalCaptionsMapsPersistedStyleFields(t *testing.T) {
	d := stitch.Document{Width: 1080, Height: 1920, Captions: []stitch.Caption{{ID: "c", Text: "LOUD WORDS\nHERE", StartUS: 0, EndUS: 2_000_000, Style: stitch.CaptionStyle{
		Font: "Anton", MaxLines: 2, MaxCharsPerLine: 10, Uppercase: true, Shadow: stitch.CaptionShadow{Color: "#112233", Blur: 2, DX: 3, DY: 4},
		OutlineLayers: []stitch.CaptionOutline{{Color: "#000000", Width: 8}, {Color: "#ff0000", Width: 3}}, LetterSpacing: .5, LineHeight: 1.05, Animation: "pop",
	}}}}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{`\xshad3.00`, `\yshad4.00`, `\blur2.00`, `\fsp0.5`, `\fscx130\fscy130`, `\t(0,120,\fscx100\fscy100)`, `\fnAnton`} {
		if !strings.Contains(ass, tag) {
			t.Errorf("missing %s in %s", tag, ass)
		}
	}
	if strings.Contains(ass, "LOUD WORDS HERE") {
		t.Fatal("max_lines/max_chars should constrain visible text")
	}
	if !strings.Contains(ass, "LOUD WORDS") {
		t.Fatalf("uppercase/line wrapping missing: %s", ass)
	}
	if strings.Count(ass, "Dialogue:") != 8 {
		t.Fatalf("want shadow, two outline layers and text on both rows, got %d", strings.Count(ass, "Dialogue:"))
	}
	if !strings.Contains(ass, `\fscy130`) || !strings.Contains(ass, `\pos(540,1822)`) || !strings.Contains(ass, `\pos(540,1872)`) {
		t.Fatalf("animation should scale both axes and line_height should space rows: %s", ass)
	}
}

func TestCaptionBounceUsesVerticalMotion(t *testing.T) {
	d := stitch.Document{Width: 640, Height: 360, Captions: []stitch.Caption{{ID: "c", Text: "bounce", StartUS: 0, EndUS: 1_000_000, Style: stitch.CaptionStyle{FontSize: 40, X: 320, Y: 180, Animation: "bounce"}}}}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ass, `\move(320,198,320,180,0,180)`) || !strings.Contains(ass, `\fscy95`) {
		t.Fatalf("bounce animation lacks vertical entrance: %s", ass)
	}
}

func TestCanonicalCaptionFadeAnimation(t *testing.T) {
	d := stitch.Document{Width: 640, Height: 360, Captions: []stitch.Caption{{ID: "fade", Text: "fade", StartUS: 0, EndUS: 1_000_000, Style: stitch.CaptionStyle{FontSize: 40, Animation: "fade"}}}}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ass, `\fad(150,150)`) {
		t.Fatalf("fade animation missing: %s", ass)
	}
}

func TestCompileCanonicalCaptionsRejectsTextBeyondSavedLineLimit(t *testing.T) {
	d := stitch.Document{Width: 640, Height: 360, Captions: []stitch.Caption{{ID: "too-many", Text: "one\ntwo", StartUS: 0, EndUS: 1_000_000, Style: stitch.CaptionStyle{MaxLines: 1}}}}
	if _, err := CompileCanonicalCaptions(d, "ass", false); err == nil || !strings.Contains(err.Error(), "exceeds max_lines 1") {
		t.Fatalf("expected clear line-limit error, got %v", err)
	}
}

func TestCompileCanonicalCaptionsMapsWordHighlightBox(t *testing.T) {
	d := stitch.Document{Width: 320, Height: 180, Captions: []stitch.Caption{{ID: "c", Text: "hello world", StartUS: 0, EndUS: 2_000_000, Alignment: "valid", Words: []stitch.Word{{Text: "hello", StartUS: 0, EndUS: 1_000_000}, {Text: "world", StartUS: 1_000_000, EndUS: 2_000_000}}, Style: stitch.CaptionStyle{WordHighlight: true, HighlightColor: "#ffff00", HighlightMode: "box"}}}}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ass, `\p1`) || !strings.Contains(ass, `\1c&H0000e6ff`) || strings.Contains(ass, `\bord8`) {
		t.Fatalf("box highlight missing: %s", ass)
	}
}

func TestWordHighlightBoxUsesMeasuredRepeatedWordAndMultilineLayout(t *testing.T) {
	d := stitch.Document{Width: 640, Height: 360, Captions: []stitch.Caption{{
		ID: "c", Text: "go go\nMMMM", StartUS: 0, EndUS: 3_000_000, Alignment: "valid",
		Words: []stitch.Word{{Text: "go", StartUS: 0, EndUS: 1_000_000}, {Text: "go", StartUS: 1_000_000, EndUS: 2_000_000}, {Text: "MMMM", StartUS: 2_000_000, EndUS: 3_000_000}},
		Style: stitch.CaptionStyle{Font: "Anton", FontSize: 48, X: 900, Y: 180, SafeArea: true, LetterSpacing: 3, LineHeight: 1.5, WordHighlight: true, HighlightMode: "box"},
	}}}
	var box strings.Builder
	style := d.Captions[0].Style
	x, y, centered := captionAnchor(style, 640, 360)
	if x != 576 || !centered {
		t.Fatalf("safe-area anchor=(%.1f,%.1f) centered=%v", x, y, centered)
	}
	row := d.Captions[0]
	row.Text = "go go"
	row.Words = row.Words[:2]
	row.Style.Y = y - 48*1.5/2
	writeHighlightBoxDialogue(&box, row, 1, 2, 1_000_000, 2_000_000, 640, 360, true)
	prefix := "go "
	line := "go go"
	expectedX := x - captionTextWidth(style, line, 48)/2 + captionTextWidth(style, prefix, 48) - 48*.08
	lineHeight := 48 * 1.5
	expectedY := y - lineHeight/2 - 48*.6 - 48*.08
	if !strings.Contains(box.String(), `\pos(`+fmt.Sprintf("%.1f,%.1f", expectedX, expectedY)+`)`) {
		t.Fatalf("box not placed using measured repeated-word row geometry; want (%.1f,%.1f), got %s", expectedX, expectedY, box.String())
	}
	if got := captionWordOffset(d.Captions[0].Text, d.Captions[0].Words, 1); got != 3 {
		t.Fatalf("second repeated word offset=%d, want 3", got)
	}
	// The third word is on row 2. Word dialogue layout must use saved line height.
	var karaoke strings.Builder
	writeWordDialogue(&karaoke, d.Captions[0], 2_000_000, 3_000_000, 2, 640, 360)
	wantY := y + lineHeight/2
	if !strings.Contains(karaoke.String(), fmt.Sprintf(`\pos(576,%.0f)`, wantY)) {
		t.Fatalf("highlighted row ignored line_height: want y %.0f, got %s", wantY, karaoke.String())
	}
}

func TestWordChunkHighlightKeepsWholeActiveGroupColored(t *testing.T) {
	words := []stitch.Word{{Text: "one"}, {Text: "two"}, {Text: "three"}}
	got := wordHighlightedText("one two three", words, 0, 2, "#ff0000")
	want := `\c&H000000ff}one two{\c} three`
	if !strings.Contains(got, want) {
		t.Fatalf("chunk highlight = %q, want first two words highlighted", got)
	}
}

func TestCompileCanonicalCaptionsAppliesPerCueWordChunking(t *testing.T) {
	d := stitch.Document{Width: 640, Height: 360, Captions: []stitch.Caption{{
		ID: "chunked", Text: "one two three", StartUS: 0, EndUS: 3_000_000,
		Alignment: "valid", Style: stitch.CaptionStyle{WordHighlight: true, ChunkWords: 2, HighlightColor: "#ff0000"},
		Words: []stitch.Word{{Text: "one", StartUS: 0, EndUS: 1_000_000}, {Text: "two", StartUS: 1_000_000, EndUS: 2_000_000}, {Text: "three", StartUS: 2_000_000, EndUS: 3_000_000}},
	}}}
	ass, err := CompileCanonicalCaptions(d, "ass", true)
	if err != nil {
		t.Fatal(err)
	}
	first := strings.Index(ass, "Dialogue:")
	second := strings.Index(ass[first+1:], "Dialogue:") + first + 1
	if first < 0 || second <= first {
		t.Fatalf("expected karaoke dialogue rows, got %q", ass)
	}
	group := ass[first:second]
	if !strings.Contains(strings.ToLower(group), `\c&h000000ff}one two{\c}`) || strings.Contains(group, `}three{\c}`) {
		t.Fatalf("first active karaoke group was not exactly two words: %q", group)
	}
}

func TestCompileCanonicalCaptionsWordHighlightRequiresValidWords(t *testing.T) {
	d := stitch.Document{Captions: []stitch.Caption{{ID: "c", Text: "hello world", StartUS: 0, EndUS: 2_000_000, Style: stitch.CaptionStyle{WordHighlight: true}, Words: []stitch.Word{{Text: "hello", StartUS: 0, EndUS: 1_000_000}}}}}
	if _, err := CompileCanonicalCaptions(d, "ass", true); err == nil {
		t.Fatal("expected pending alignment error")
	}
	d.Captions[0].Alignment = "valid"
	d.Captions[0].Words = append(d.Captions[0].Words, stitch.Word{Text: "world", StartUS: 1_000_000, EndUS: 2_000_000})
	ass, err := CompileCanonicalCaptions(d, "ass", true)
	if err != nil || !strings.Contains(strings.ToUpper(ass), "0000FFFF") || strings.Count(ass, "Dialogue:") < 2 {
		t.Fatalf("ass=%q err=%v", ass, err)
	}
}

func TestCompileCanonicalCaptionsExportOptionEnablesWordHighlight(t *testing.T) {
	d := stitch.Document{Width: 640, Height: 360, Captions: []stitch.Caption{{
		ID: "c", Text: "hello world", StartUS: 0, EndUS: 2_000_000,
		Alignment: "valid", Words: []stitch.Word{{Text: "hello", StartUS: 0, EndUS: 1_000_000}, {Text: "world", StartUS: 1_000_000, EndUS: 2_000_000}},
	}}}
	ass, err := CompileCanonicalCaptions(d, "ass", true)
	if err != nil || !strings.Contains(strings.ToLower(ass), "0000ffff") || strings.Count(ass, "Dialogue:") < 2 {
		t.Fatalf("global word highlight was not rendered: ass=%q err=%v", ass, err)
	}
	if d.Captions[0].Style.WordHighlight {
		t.Fatal("compile mutated the canonical caption style")
	}
}
