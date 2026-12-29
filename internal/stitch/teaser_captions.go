package stitch

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// TeaserCaptionMargins describes normalized safe-area margins for a 9:16 canvas.
type TeaserCaptionMargins struct {
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
}

// TeaserCaptionOptions controls deterministic teaser caption formatting.
type TeaserCaptionOptions struct {
	CaptionIDs      []string             `json:"caption_ids,omitempty"`
	Style           string               `json:"style,omitempty"`
	ShowCreatorID   string               `json:"show_creator_id,omitempty"`
	Font            string               `json:"font,omitempty"`
	FontSize        *float64             `json:"font_size,omitempty"`
	Bold            *bool                `json:"bold,omitempty"`
	OutlineWidth    *float64             `json:"outline_width,omitempty"`
	OutlineColor    string               `json:"outline_color,omitempty"`
	MaxCharsPerLine int                  `json:"max_chars_per_line,omitempty"`
	MaxLines        int                  `json:"max_lines,omitempty"`
	MaxPhraseChars  int                  `json:"max_phrase_chars,omitempty"`
	Margins         TeaserCaptionMargins `json:"margins,omitempty"`
	CanvasWidth     int                  `json:"canvas_width,omitempty"`
	CanvasHeight    int                  `json:"canvas_height,omitempty"`
	ChunkWords      int                  `json:"chunk_words,omitempty"`
	Uppercase       *bool                `json:"uppercase,omitempty"`
	Shadow          *CaptionShadow       `json:"shadow,omitempty"`
	OutlineLayers   []CaptionOutline     `json:"outline_layers,omitempty"`
	LetterSpacing   *float64             `json:"letter_spacing,omitempty"`
	LineHeight      *float64             `json:"line_height,omitempty"`
	Animation       string               `json:"animation,omitempty"`
	HighlightMode   string               `json:"highlight_mode,omitempty"`
	HighlightBG     string               `json:"highlight_bg,omitempty"`
	PresetStyle     *CaptionStyle        `json:"preset_style,omitempty"`
}

// TeaserCaptionSource preserves the archive source mapping for a formatted cue.
type TeaserCaptionSource struct {
	CaptionID     string `json:"caption_id"`
	SourceVideoID string `json:"source_video_id,omitempty"`
	SourceStartUS int64  `json:"source_start_us"`
	SourceEndUS   int64  `json:"source_end_us"`
	URI           string `json:"uri,omitempty"`
	WebPath       string `json:"web_path,omitempty"`
}

// TeaserCaptionResult is the pure formatting result and its review warnings.
type TeaserCaptionResult struct {
	Captions     []Caption             `json:"captions"`
	Sources      []TeaserCaptionSource `json:"sources"`
	Warnings     []string              `json:"warnings,omitempty"`
	Alignment    map[string]string     `json:"alignment"`
	Margins      TeaserCaptionMargins  `json:"margins"`
	DeleteIDs    []string              `json:"delete_ids,omitempty"`
	Replacements map[string][]string   `json:"replacements,omitempty"`
}

// NewTeaserCaptionOperation creates a stable operation that can optionally import and style captions atomically.
func NewTeaserCaptionOperation(opts TeaserCaptionOptions, importSegmentID, importLanguage string) (Operation, error) {
	return Operation{Type: "style_teaser_captions", ImportSegmentID: importSegmentID, ImportLanguage: importLanguage, TeaserCaption: &opts}, nil
}

const (
	defaultTeaserLines = 2
	defaultPhraseChars = 64
)

// StyleTeaserCaptions formats selected captions for a 9:16 teaser without changing their evidence timing.
func StyleTeaserCaptions(d Document, opts TeaserCaptionOptions) (TeaserCaptionResult, error) {
	if err := Validate(d); err != nil {
		return TeaserCaptionResult{}, err
	}
	if opts.ChunkWords == 0 && opts.PresetStyle != nil {
		opts.ChunkWords = opts.PresetStyle.ChunkWords
	}
	opts = teaserOptionsForDocument(d, opts)
	chars, lines, phraseChars, margins, style, err := validateTeaserCaptionOptions(opts, defaultCaptionSeam(d, opts))
	if err != nil {
		return TeaserCaptionResult{}, err
	}
	style.MaxLines = lines
	style.MaxCharsPerLine = chars
	style.ChunkWords = opts.ChunkWords
	if opts.Uppercase != nil {
		style.Uppercase = *opts.Uppercase
	}
	if opts.Shadow != nil {
		style.Shadow = *opts.Shadow
	}
	if opts.OutlineLayers != nil {
		style.OutlineLayers = append([]CaptionOutline(nil), opts.OutlineLayers...)
	}
	if opts.LetterSpacing != nil {
		style.LetterSpacing = *opts.LetterSpacing
	}
	if opts.LineHeight != nil {
		style.LineHeight = *opts.LineHeight
	}
	if opts.Animation != "" {
		style.Animation = opts.Animation
	}
	if opts.HighlightMode != "" {
		style.HighlightMode = opts.HighlightMode
	}
	if opts.HighlightBG != "" {
		style.HighlightBG = opts.HighlightBG
	}
	if err := ValidateCaptionStyle(style); err != nil {
		return TeaserCaptionResult{}, err
	}
	selected := map[string]bool{}
	for _, id := range opts.CaptionIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			return TeaserCaptionResult{}, fmt.Errorf("caption_ids cannot contain an empty id")
		}
		selected[id] = true
	}
	if len(selected) == 0 {
		for _, c := range d.Captions {
			selected[c.ID] = true
		}
	}

	out := TeaserCaptionResult{Margins: margins, Alignment: map[string]string{}, Replacements: map[string][]string{}}
	// A replaced cue must not be minted onto an id another speaker still owns.
	taken := map[string]bool{}
	for _, s := range d.Segments {
		taken[s.ID] = true
	}
	for _, o := range d.Overlays {
		taken[o.ID] = true
	}
	for _, c := range d.Captions {
		taken[c.ID] = true
	}
	seen := map[string]bool{}
	for _, c := range d.Captions {
		if !selected[c.ID] {
			continue
		}
		seen[c.ID] = true
		if opts.ChunkWords > 0 && !(c.Alignment == "valid" && verifiedCaptionWords(c)) && c.EndUS-c.StartUS < int64((len(strings.Fields(c.Text))+opts.ChunkWords-1)/opts.ChunkWords) {
			return TeaserCaptionResult{}, fmt.Errorf("caption %q is too short to split into positive estimated chunk timings", c.ID)
		}
		formatted, warnings := formatTeaserCaption(c, style, chars, lines, phraseChars, opts.CanvasWidth, opts.CanvasHeight, opts.ChunkWords)
		replace := len(formatted) > 1
		if !replace && len(formatted) == 1 && c.Alignment == "valid" && verifiedCaptionWords(c) && formatted[0].Text != c.Text {
			replace = true
		}
		if replace {
			out.DeleteIDs = append(out.DeleteIDs, c.ID)
			out.Replacements[c.ID] = make([]string, 0, len(formatted))
			n := 1
			for i := range formatted {
				id := teaserPhraseID(c.ID, n)
				for taken[id] {
					n++
					if n > len(taken)+len(formatted)+8 {
						return TeaserCaptionResult{}, fmt.Errorf("caption %q has no free phrase id", c.ID)
					}
					id = teaserPhraseID(c.ID, n)
				}
				formatted[i].ID = id
				taken[id] = true
				out.Replacements[c.ID] = append(out.Replacements[c.ID], id)
				n++
			}
		} else if len(formatted) == 1 {
			formatted[0].ID = c.ID
		}
		out.Captions = append(out.Captions, formatted...)
		out.Warnings = append(out.Warnings, warnings...)
		for _, x := range formatted {
			state := x.Alignment
			if state == "" {
				state = "unaligned"
			}
			out.Alignment[x.ID] = state
			out.Sources = append(out.Sources, teaserCaptionSource(x))
		}
	}
	for id := range selected {
		if !seen[id] {
			return TeaserCaptionResult{}, fmt.Errorf("caption %q not found", id)
		}
	}
	if len(out.Captions) == 0 {
		return TeaserCaptionResult{}, fmt.Errorf("no captions selected")
	}
	if msg, ok := teaserLineFitWarning(opts.MaxCharsPerLine, chars); ok {
		out.Warnings = append(out.Warnings, msg)
	}
	return out, nil
}

// ValidateTeaserCaptionOptions validates formatting controls before captions are imported.
func ValidateTeaserCaptionOptions(opts TeaserCaptionOptions) error {
	_, _, _, _, _, err := validateTeaserCaptionOptions(opts, false)
	return err
}

// TeaserCaptionReport describes committed captions without changing their text or timing.
func TeaserCaptionReport(d Document, opts TeaserCaptionOptions, ids []string) (TeaserCaptionResult, error) {
	opts = teaserOptionsForDocument(d, opts)
	chars, _, _, margins, style, err := validateTeaserCaptionOptions(opts, false)
	if err != nil {
		return TeaserCaptionResult{}, err
	}
	selected := map[string]bool{}
	for _, id := range ids {
		selected[strings.TrimSpace(id)] = true
	}
	if len(selected) == 0 {
		for _, c := range d.Captions {
			selected[c.ID] = true
		}
	}
	r := TeaserCaptionResult{Margins: margins, Alignment: map[string]string{}}
	for _, c := range d.Captions {
		if !selected[c.ID] {
			continue
		}
		r.Captions = append(r.Captions, c)
		r.Sources = append(r.Sources, teaserCaptionSource(c))
		state := c.Alignment
		if state == "" {
			state = "unaligned"
		}
		r.Alignment[c.ID] = state
		if state != "valid" {
			warning := fmt.Sprintf("caption %s needs alignment; phrase timing remains at source cue level", c.ID)
			if style.WordHighlight {
				warning = fmt.Sprintf("caption %s needs alignment before word highlighting", c.ID)
			}
			r.Warnings = append(r.Warnings, warning)
		}
	}
	if len(r.Captions) == 0 {
		return TeaserCaptionResult{}, fmt.Errorf("no committed captions selected")
	}
	if msg, ok := teaserLineFitWarning(opts.MaxCharsPerLine, chars); ok {
		r.Warnings = append(r.Warnings, msg)
	}
	return r, nil
}

func teaserOptionsForDocument(d Document, opts TeaserCaptionOptions) TeaserCaptionOptions {
	if opts.CanvasWidth == 0 && d.Width > 0 {
		opts.CanvasWidth = d.Width
	}
	if opts.CanvasHeight == 0 && d.Height > 0 {
		opts.CanvasHeight = d.Height
	}
	return opts
}

func validateTeaserCaptionOptions(opts TeaserCaptionOptions, seam bool) (int, int, int, TeaserCaptionMargins, CaptionStyle, error) {
	if opts.ChunkWords == 0 && opts.PresetStyle != nil {
		opts.ChunkWords = opts.PresetStyle.ChunkWords
	}
	lines := opts.MaxLines
	if lines == 0 {
		if opts.PresetStyle != nil && opts.PresetStyle.MaxLines > 0 {
			lines = opts.PresetStyle.MaxLines
		} else {
			lines = defaultTeaserLines
		}
	}
	if lines < 1 || lines > 6 {
		return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("max_lines must be between 1 and 6")
	}
	requested := opts.MaxCharsPerLine
	if requested == 0 && opts.PresetStyle != nil && opts.PresetStyle.MaxCharsPerLine > 0 {
		requested = opts.PresetStyle.MaxCharsPerLine
	}
	if requested != 0 && (requested < 1 || requested > 160) {
		return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("max_chars_per_line must be between 1 and 160")
	}
	if opts.ChunkWords < 0 || opts.ChunkWords > 3 {
		return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("chunk_words must be between 1 and 3")
	}
	margins, err := normalizeTeaserMargins(opts.Margins)
	if err != nil {
		return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, err
	}
	width, height := opts.CanvasWidth, opts.CanvasHeight
	if width == 0 {
		width = 1080
	}
	if height == 0 {
		height = 1920
	}
	if width < 90 || height < 160 || float64(height)/float64(width) < 1.6 || float64(height)/float64(width) > 1.9 {
		return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("canvas must be a bounded 9:16 portrait canvas")
	}
	style := CaptionStyle{}
	if opts.PresetStyle != nil {
		style = clone(*opts.PresetStyle)
	} else {
		style, err = teaserStyle(opts.Style, width, height, margins, seam)
		if err != nil {
			return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, err
		}
	}

	if opts.Font != "" {
		if len(opts.Font) > 160 || strings.ContainsAny(opts.Font, "\x00\r\n") {
			return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("font must be a family name of at most 160 characters")
		}
		style.Font = strings.TrimSpace(opts.Font)
		if !CaptionFontKnown(style.Font) {
			return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, UnknownCaptionFontError(style.Font)
		}
		style.Font = CanonicalCaptionFont(style.Font)
	}
	if opts.FontSize != nil {
		if math.IsNaN(*opts.FontSize) || math.IsInf(*opts.FontSize, 0) || *opts.FontSize < 1 || *opts.FontSize > 512 {
			return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("font_size must be between 1 and 512")
		}
		style.FontSize = *opts.FontSize
	}
	if opts.Bold != nil {
		style.Bold = *opts.Bold
	}
	if opts.OutlineWidth != nil {
		if math.IsNaN(*opts.OutlineWidth) || math.IsInf(*opts.OutlineWidth, 0) || *opts.OutlineWidth < 0 || *opts.OutlineWidth > 64 {
			return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("outline_width must be between 0 and 64")
		}
		style.OutlineWidth = *opts.OutlineWidth
	}
	if opts.OutlineColor != "" {
		color := strings.TrimSpace(opts.OutlineColor)
		if len(color) != 7 || color[0] != '#' {
			return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("outline_color must be #RRGGBB")
		}
		if _, err := hex.DecodeString(color[1:]); err != nil {
			return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("outline_color must be #RRGGBB")
		}
		style.OutlineColor = color
	}
	budget := TeaserCaptionRuneBudget(width, style.FontSize, margins.Left, margins.Right)
	chars := requested
	if chars == 0 || chars > budget {
		chars = budget
	}
	phraseChars := opts.MaxPhraseChars
	if phraseChars == 0 {
		phraseChars = chars * lines
		if phraseChars < defaultPhraseChars {
			phraseChars = defaultPhraseChars
		}
	}
	if phraseChars < chars || phraseChars > 480 {
		return 0, 0, 0, TeaserCaptionMargins{}, CaptionStyle{}, fmt.Errorf("max_phrase_chars must be between max_chars_per_line and 480")
	}
	return chars, lines, phraseChars, margins, style, nil
}

func teaserLineFitWarning(requested, budget int) (string, bool) {
	if requested <= budget {
		return "", false
	}
	return fmt.Sprintf("wrapped to %d characters so the line fits the canvas", budget), true
}

func normalizeTeaserMargins(m TeaserCaptionMargins) (TeaserCaptionMargins, error) {
	if captionMarginsUnset(m) {
		m = TeaserCaptionMargins{Left: teaserMarginSide, Right: teaserMarginSide, Top: teaserMarginTop, Bottom: teaserMarginBottom}
	}
	for _, v := range []float64{m.Left, m.Right, m.Top, m.Bottom} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v >= .5 {
			return TeaserCaptionMargins{}, fmt.Errorf("safe margins must be between 0 and 0.5")
		}
	}
	if m.Left+m.Right >= 1 || m.Top+m.Bottom >= 1 {
		return TeaserCaptionMargins{}, fmt.Errorf("safe margins leave no usable 9:16 canvas")
	}
	return m, nil
}

func teaserStyle(name string, width, height int, margins TeaserCaptionMargins, seam bool) (CaptionStyle, error) {
	scale := math.Min(float64(width)/1080, float64(height)/1920)
	fontSize := 64 * scale
	if fontSize < 24 {
		fontSize = 24
	}
	if fontSize > 96 {
		fontSize = 96
	}
	x := teaserCaptionCenterX(width, margins.Left, margins.Right)
	y := float64(height) * (1 - margins.Bottom)
	if seam {
		// Even two-pane stack: the seam is the midline, not the lower third.
		x = float64(width) / 2
		y = float64(height) / 2
	}
	if minY := float64(height)*margins.Top + fontSize; y < minY {
		return CaptionStyle{}, fmt.Errorf("safe margins leave no readable caption block")
	}
	style := CaptionStyle{Font: "Tomorrow", Color: "#ffffff", FontSize: fontSize, X: x, Y: y, SafeArea: true}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "basic", "clean":
	case "bold":
		style.Bold = true
		style.OutlineColor = "#000000"
		style.OutlineWidth = HeavyOutlineWidth(width)
	case "outlined", "outline":
		style.OutlineColor = "#000000"
		style.OutlineWidth = outlinedWidth(width)
	case "karaoke", "highlight":
		style.Bold = true
		style.WordHighlight = true
		style.HighlightColor = "#ffd166"
		style.OutlineColor = "#000000"
		style.OutlineWidth = HeavyOutlineWidth(width)
	default:
		return CaptionStyle{}, fmt.Errorf("unsupported teaser caption style %q", name)
	}
	return style, nil
}

// TeaserCaptionRuneBudget is the longest line, in runes, that the check_teaser
// estimator (fontSize*0.6 per rune) can place on this canvas. The line is
// centered on the styled x. The limit is the safe width and the distance from
// that center to the canvas edges. A line of the returned length stays inside
// the canvas; an exact edge landing loses one rune so rounding cannot trip
// the checker.
func TeaserCaptionRuneBudget(canvasWidth int, fontSize float64, left, right float64) int {
	const minBudget = 8
	const maxBudget = 160
	if canvasWidth <= 0 || !(fontSize > 0) || math.IsNaN(fontSize) || math.IsInf(fontSize, 0) ||
		math.IsNaN(left) || math.IsInf(left, 0) || math.IsNaN(right) || math.IsInf(right, 0) ||
		left < 0 || right < 0 || left+right >= 1 {
		return minBudget
	}
	safeFrac := 1 - left - right
	safeWidth := float64(canvasWidth) * safeFrac
	if !(safeWidth > 0) {
		return minBudget
	}
	centerX := teaserCaptionCenterX(canvasWidth, left, right)
	canvasFit := centerX
	if other := float64(canvasWidth) - centerX; other < canvasFit {
		canvasFit = other
	}
	canvasFit *= 2
	limit := safeWidth
	if canvasFit < limit {
		limit = canvasFit
	}
	if !(limit > 0) {
		return minBudget
	}
	// Thousandths of a pixel. The divisor is at least 1, and 600/1000 is the
	// checker's 0.6 factor.
	perRuneMilli := int64(math.Ceil(fontSize * 600))
	if perRuneMilli < 1 {
		perRuneMilli = 1
	}
	limitMilli := int64(math.Floor(limit*1000 + 1e-9))
	if limitMilli < 1 {
		return minBudget
	}
	budget := int(limitMilli / perRuneMilli)
	if budget > maxBudget {
		budget = maxBudget
	}
	for budget > 1 && captionRuneLineOnEdge(canvasWidth, centerX, fontSize, budget) {
		budget--
	}
	if budget < minBudget {
		return minBudget
	}
	return budget
}

func teaserCaptionCenterX(canvasWidth int, left, right float64) float64 {
	safe := 1 - left - right
	return float64(canvasWidth) * (left + safe/2)
}

func captionRuneLineOnEdge(canvasWidth int, centerX, fontSize float64, runes int) bool {
	width := float64(runes) * fontSize * 0.6
	leftEdge := centerX - width/2
	rightEdge := centerX + width/2
	return leftEdge <= 0 || rightEdge >= float64(canvasWidth)
}

// CaptionLineOverflows reports whether text at style would cross the canvas
// using the same width rule as check_teaser: runes * fontSize * 0.6, centered
// on style X and Y. A zero font size is not estimated.
func CaptionLineOverflows(canvasWidth, canvasHeight int, style CaptionStyle, text string) bool {
	if style.FontSize <= 0 {
		return false
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	maxLineRunes := 0
	for _, line := range strings.Split(normalized, "\n") {
		if n := utf8.RuneCountInString(line); n > maxLineRunes {
			maxLineRunes = n
		}
	}
	estimatedWidth := float64(maxLineRunes) * style.FontSize * 0.6
	lineHeight := style.FontSize * 1.2
	lineCount := len(strings.Split(normalized, "\n"))
	if lineCount < 1 {
		lineCount = 1
	}
	estimatedHeight := lineHeight * float64(lineCount)
	centerX, centerY := style.X, style.Y
	if centerX == 0 {
		centerX = float64(canvasWidth) / 2
	}
	if centerY == 0 {
		centerY = float64(canvasHeight) - lineHeight
	}
	return centerX-estimatedWidth/2 < 0 || centerX+estimatedWidth/2 > float64(canvasWidth) || centerY-estimatedHeight/2 < 0 || centerY+estimatedHeight/2 > float64(canvasHeight)
}

// fitTeaserCaptionOnCanvas lifts a bottom-anchored block when the wrapped
// lines would extend past the canvas. The checker treats Y as the center of
// the whole block. X and cue timing stay put.
func fitTeaserCaptionOnCanvas(style CaptionStyle, canvasWidth, canvasHeight int, text string) CaptionStyle {
	if style.FontSize <= 0 || canvasHeight <= 0 {
		return style
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	n := len(strings.Split(normalized, "\n"))
	if n < 1 {
		n = 1
	}
	lineHeight := style.FontSize * 1.2
	estimatedHeight := lineHeight * float64(n)
	centerY := style.Y
	if centerY == 0 {
		centerY = float64(canvasHeight) - lineHeight
	}
	if centerY-estimatedHeight/2 >= 0 && centerY+estimatedHeight/2 <= float64(canvasHeight) {
		return style
	}
	y := centerY
	if y+estimatedHeight/2 > float64(canvasHeight) {
		y = float64(canvasHeight) - estimatedHeight/2
	}
	if y-estimatedHeight/2 < 0 {
		y = estimatedHeight / 2
	}
	style.Y = y
	return style
}

func formatTeaserCaption(c Caption, style CaptionStyle, maxChars, maxLines, maxPhraseChars, canvasWidth, canvasHeight, chunkWords int) ([]Caption, []string) {
	if canvasWidth <= 0 {
		canvasWidth = 1080
	}
	if canvasHeight <= 0 {
		canvasHeight = 1920
	}
	warnings := []string{}
	if c.Alignment == "valid" && verifiedCaptionWords(c) {
		// ASS word highlighting reconstructs one dialogue for each active word.
		// Keep those phrases to one physical line so every highlighted dialogue
		// has the same readable layout.
		groupLines := maxLines
		if style.WordHighlight {
			groupLines = 1
		}
		groups := groupTeaserWords(c.Words, maxChars, groupLines, maxPhraseChars)
		if chunkWords > 0 {
			groups = chunkCaptionWords(c.Words, chunkWords)
		}
		if len(groups) > 0 {
			out := make([]Caption, 0, len(groups))
			cursor := c.StartUS
			for i, words := range groups {
				x := c
				x.ID = teaserPhraseID(c.ID, i)
				x.Text = teaserWordsText(words, maxChars)
				if style.Uppercase {
					x.Text = strings.ToUpper(x.Text)
				}
				x.Words = append([]Word(nil), words...)
				if style.Uppercase {
					for j := range x.Words {
						x.Words[j].Text = strings.ToUpper(x.Words[j].Text)
					}
				}
				x.StartUS = cursor
				x.EndUS = c.EndUS
				if i+1 < len(groups) {
					x.EndUS = groups[i+1][0].StartUS
				}
				if x.EndUS <= x.StartUS {
					warnings = append(warnings, fmt.Sprintf("caption %s could not form positive word chunk intervals", c.ID))
					continue
				}
				x.SourceStartUS, x.SourceEndUS = sourceBoundsForWords(c, words[0], words[len(words)-1])
				x.Style = fitTeaserCaptionOnCanvas(style, canvasWidth, canvasHeight, x.Text)
				x.Alignment = "valid"
				// The original alignment key hashes the old cue. Preserve words and source
				// state, but do not claim the old key describes this newly split phrase.
				x.AlignmentKey = ""
				out = append(out, x)
				cursor = x.EndUS
			}
			if len(out) > 1 || out[0].Text != c.Text {
				warnings = append(warnings, fmt.Sprintf("caption %s was split using verified word timings", c.ID))
			}
			return out, warnings
		}
	}

	if style.WordHighlight {
		style.WordHighlight = false
		warnings = append(warnings, fmt.Sprintf("caption %s needs alignment before word highlighting; phrase timing retained", c.ID))
	}
	text := c.Text
	if style.Uppercase {
		text = strings.ToUpper(text)
	}
	if chunkWords > 0 {
		groups := splitUnalignedWords(text, chunkWords)
		out := estimatedCaptionChunks(c, groups, style, canvasWidth, canvasHeight)
		if len(out) > 1 || (len(out) == 1 && out[0].Text != c.Text) {
			warnings = append(warnings, fmt.Sprintf("caption %s was split into %d estimated word chunks; needs alignment", c.ID, len(out)))
		}
		return out, warnings
	}
	lines := wrapTeaserText(text, maxChars)
	if len(lines) > maxLines {
		chunks := (len(lines) + maxLines - 1) / maxLines
		if c.EndUS-c.StartUS >= int64(chunks) {
			out := make([]Caption, 0, chunks)
			total := 0
			for _, line := range lines {
				total += utf8.RuneCountInString(line)
			}
			used := 0
			start := c.StartUS
			for i := 0; i < len(lines); i += maxLines {
				stop := i + maxLines
				if stop > len(lines) {
					stop = len(lines)
				}
				text := strings.Join(lines[i:stop], "\n")
				for _, line := range lines[i:stop] {
					used += utf8.RuneCountInString(line)
				}
				end := c.StartUS + int64(float64(c.EndUS-c.StartUS)*float64(used)/float64(total))
				remaining := (len(lines) - stop + maxLines - 1) / maxLines
				if end < start+1 {
					end = start + 1
				}
				if end > c.EndUS-int64(remaining) {
					end = c.EndUS - int64(remaining)
				}
				if stop == len(lines) {
					end = c.EndUS
				}
				x := c
				x.Text = text
				x.StartUS, x.EndUS = start, end
				x.Words = nil
				x.Alignment = "unaligned"
				x.AlignmentKey = ""
				x.Style = fitTeaserCaptionOnCanvas(style, canvasWidth, canvasHeight, text)
				out = append(out, x)
				start = end
			}
			warnings = append(warnings, fmt.Sprintf("caption %s was split to at most %d lines using estimated phrase timing; needs alignment; original source cue bounds retained", c.ID, maxLines))
			return out, warnings
		}
		// A sub-microsecond phrase cannot be subdivided into positive intervals.
		lines = lines[:maxLines]
		warnings = append(warnings, fmt.Sprintf("caption %s was truncated to %d lines because its duration cannot fit positive phrase intervals; needs alignment", c.ID, maxLines))
	}
	x := c
	x.Text = strings.Join(lines, "\n")
	x.Style = fitTeaserCaptionOnCanvas(style, canvasWidth, canvasHeight, x.Text)
	if c.Alignment != "valid" || !verifiedCaptionWords(c) {
		x.Alignment = "unaligned"
		x.Words = nil
		x.AlignmentKey = ""
		if c.Text != "" {
			warnings = append(warnings, fmt.Sprintf("caption %s has no verified word timings; source cue timing and provenance were retained", c.ID))
		}
	}
	return []Caption{x}, warnings
}

func chunkCaptionWords(words []Word, chunk int) [][]Word {
	if chunk < 1 {
		return nil
	}
	out := make([][]Word, 0, (len(words)+chunk-1)/chunk)
	for i := 0; i < len(words); i += chunk {
		end := i + chunk
		if end > len(words) {
			end = len(words)
		}
		out = append(out, append([]Word(nil), words[i:end]...))
	}
	return out
}

func splitUnalignedWords(text string, chunk int) [][]string {
	words := strings.Fields(text)
	out := make([][]string, 0, (len(words)+chunk-1)/chunk)
	for i := 0; i < len(words); i += chunk {
		end := i + chunk
		if end > len(words) {
			end = len(words)
		}
		out = append(out, words[i:end])
	}
	return out
}

func estimatedCaptionChunks(source Caption, chunks [][]string, style CaptionStyle, width, height int) []Caption {
	total := 0
	for _, g := range chunks {
		for _, w := range g {
			total += utf8.RuneCountInString(w)
		}
	}
	if total == 0 || len(chunks) == 0 {
		return []Caption{source}
	}
	used := 0
	start := source.StartUS
	out := make([]Caption, 0, len(chunks))
	for i, g := range chunks {
		count := 0
		for _, w := range g {
			count += utf8.RuneCountInString(w)
		}
		used += count
		end := source.StartUS + int64(float64(source.EndUS-source.StartUS)*float64(used)/float64(total))
		remaining := len(chunks) - i - 1
		if end < start+1 {
			end = start + 1
		}
		if end > source.EndUS-int64(remaining) {
			end = source.EndUS - int64(remaining)
		}
		if i == len(chunks)-1 {
			end = source.EndUS
		}
		c := source
		c.ID = teaserPhraseID(source.ID, i)
		c.Text = strings.Join(g, " ")
		c.StartUS = start
		c.EndUS = end
		c.Words = nil
		c.Alignment = "estimated"
		c.AlignmentKey = ""
		c.Style = fitTeaserCaptionOnCanvas(style, width, height, c.Text)
		c.SourceStartUS, c.SourceEndUS = captionSourceRange(source, start, end)
		out = append(out, c)
		start = end
	}
	return out
}

func verifiedCaptionWords(c Caption) bool {
	if c.Alignment != "valid" || len(c.Words) == 0 {
		return false
	}
	parts := make([]string, 0, len(c.Words))
	last := c.StartUS
	for _, w := range c.Words {
		if strings.TrimSpace(w.Text) == "" || w.StartUS < c.StartUS || w.EndUS <= w.StartUS || w.EndUS > c.EndUS || w.StartUS < last {
			return false
		}
		parts = append(parts, w.Text)
		last = w.EndUS
	}
	return normalizeTeaserText(strings.Join(parts, " ")) == normalizeTeaserText(c.Text)
}

// normalizeTeaserText is deliberately small and deterministic: it collapses
// whitespace and applies case folding while retaining punctuation and
// non-Latin letters, so timing cannot be attached to text that differs in
// substance from the source cue.
func normalizeTeaserText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

func groupTeaserWords(words []Word, maxChars, maxLines, maxPhraseChars int) [][]Word {
	var groups [][]Word
	var group []Word
	lineChars := 0
	lineCount := 1
	phraseChars := 0
	flush := func() {
		if len(group) > 0 {
			groups = append(groups, group)
		}
		group = nil
		lineChars, lineCount, phraseChars = 0, 1, 0
	}
	for _, w := range words {
		wordChars := utf8.RuneCountInString(strings.TrimSpace(w.Text))
		if wordChars == 0 {
			continue
		}
		space := 0
		if lineChars > 0 {
			space = 1
		}
		nextLineChars := lineChars + space + wordChars
		nextLineCount := lineCount
		if lineChars > 0 && nextLineChars > maxChars {
			nextLineCount++
			nextLineChars = wordChars
		}
		nextPhraseChars := phraseChars + space + wordChars
		if len(group) > 0 && (nextLineCount > maxLines || nextPhraseChars > maxPhraseChars) {
			flush()
			space = 0
			nextLineChars, nextLineCount, nextPhraseChars = wordChars, 1, wordChars
		}
		group = append(group, w)
		lineChars, lineCount, phraseChars = nextLineChars, nextLineCount, nextPhraseChars
	}
	flush()
	return groups
}

func teaserWordsText(words []Word, maxChars int) string {
	parts := make([]string, 0, len(words))
	for _, w := range words {
		parts = append(parts, strings.TrimSpace(w.Text))
	}
	return strings.Join(wrapTeaserText(strings.Join(parts, " "), maxChars), "\n")
}

// TeaserCaptionOperations turns a deterministic formatting result into typed Stitch operations.
func TeaserCaptionOperations(formatted TeaserCaptionResult) []Operation {
	return teaserCaptionOperations(formatted, nil)
}

// TeaserCaptionOperationsForDocument preserves timing-link memberships while replacing split captions.
func TeaserCaptionOperationsForDocument(before Document, formatted TeaserCaptionResult) []Operation {
	return teaserCaptionOperations(formatted, before.TimingLinks)
}

// CaptionAlignmentOperations queues forced alignment for newly formatted cues
// through the regular revisioned operation path. Dry runs only apply these
// operations to an in-memory document; Store.Commit is the only queue writer.
func CaptionAlignmentOperations(formatted TeaserCaptionResult, options TeaserCaptionOptions) []Operation {
	if options.ChunkWords == 0 && options.Style != "karaoke" && (options.PresetStyle == nil || !options.PresetStyle.WordHighlight) {
		return nil
	}
	ops := make([]Operation, 0, len(formatted.Captions))
	for _, c := range formatted.Captions {
		if c.Alignment == "valid" {
			continue
		}
		lang := strings.TrimSpace(c.Language)
		if lang == "" {
			lang = "en"
		}
		ops = append(ops, Operation{Type: "request_alignment", TargetID: c.ID, Language: lang, ModelVersion: "whisperx"})
	}
	return ops
}

func teaserCaptionOperations(formatted TeaserCaptionResult, groups []Group) []Operation {
	ops := make([]Operation, 0, len(formatted.DeleteIDs)+len(formatted.Captions))
	seen := map[string]bool{}
	for _, id := range formatted.DeleteIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ops = append(ops, Operation{Type: "delete_caption", TargetID: id})
	}
	for i := range formatted.Captions {
		c := formatted.Captions[i]
		ops = append(ops, Operation{Type: "upsert_caption", Caption: &c})
	}
	deleted := map[string]bool{}
	for _, id := range formatted.DeleteIDs {
		deleted[id] = true
	}
	changed := map[string]bool{}
	for _, group := range groups {
		for _, id := range group.Members {
			if _, ok := formatted.Replacements[id]; ok || deleted[id] {
				changed[group.ID] = true
				break
			}
		}
	}
	// Keep an id in the group that already owns it. Rebuilt link_timing must not copy it into a second speaker group.
	claimed := map[string]bool{}
	for _, group := range groups {
		if changed[group.ID] {
			continue
		}
		for _, id := range group.Members {
			claimed[id] = true
		}
	}
	for _, group := range groups {
		if !changed[group.ID] {
			continue
		}
		members := make([]string, 0, len(group.Members))
		seenMember := map[string]bool{}
		for _, id := range group.Members {
			add := []string{id}
			if replacements, ok := formatted.Replacements[id]; ok {
				add = replacements
			} else if deleted[id] {
				continue
			}
			for _, member := range add {
				if member == "" || seenMember[member] || claimed[member] {
					continue
				}
				seenMember[member] = true
				claimed[member] = true
				members = append(members, member)
			}
		}
		updated := Group{ID: group.ID, Members: members}
		if len(members) >= 2 {
			ops = append(ops, Operation{Type: "link_timing", Group: &updated})
		} else {
			ops = append(ops, Operation{Type: "unlink_timing", Group: &Group{ID: group.ID}})
		}
	}
	return ops
}

func wrapTeaserText(text string, maxChars int) []string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return []string{""}
	}
	var lines []string
	current := ""
	flush := func() {
		if current != "" {
			lines = append(lines, current)
			current = ""
		}
	}
	for _, field := range fields {
		if utf8.RuneCountInString(field) > maxChars {
			flush()
			runes := []rune(field)
			for len(runes) > maxChars {
				lines = append(lines, string(runes[:maxChars]))
				runes = runes[maxChars:]
			}
			current = string(runes)
			continue
		}
		candidate := field
		if current != "" {
			candidate = current + " " + field
		}
		if utf8.RuneCountInString(candidate) > maxChars {
			flush()
		}
		if current == "" {
			current = field
		} else if utf8.RuneCountInString(current+" "+field) <= maxChars {
			current += " " + field
		}
	}
	flush()
	return lines
}

func teaserPhraseID(original string, n int) string {
	if n == 0 {
		return original
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("teaser-caption:%s:%d", original, n)))
	return "teaser-" + hex.EncodeToString(h[:16])
}

func sourceBoundsForWords(c Caption, first, last Word) (int64, int64) {
	return captionSourceRange(c, first.StartUS, last.EndUS)
}

// A speed-adjusted caption covers a different span in the source.
func captionSourceRange(c Caption, start, end int64) (int64, int64) {
	if c.SourceEndUS <= c.SourceStartUS || c.EndUS <= c.StartUS {
		return c.SourceStartUS, c.SourceEndUS
	}
	rate := float64(c.SourceEndUS-c.SourceStartUS) / float64(c.EndUS-c.StartUS)
	source := func(t int64) int64 {
		offset := max(int64(0), min(t, c.EndUS)-c.StartUS)
		return c.SourceStartUS + int64(math.Round(float64(offset)*rate))
	}
	return source(start), source(end)
}

func teaserCaptionSource(c Caption) TeaserCaptionSource {
	s := TeaserCaptionSource{CaptionID: c.ID, SourceVideoID: c.SourceVideoID, SourceStartUS: c.SourceStartUS, SourceEndUS: c.SourceEndUS}
	if c.SourceVideoID != "" {
		s.URI = "rewind://video/" + c.SourceVideoID
		s.WebPath = fmt.Sprintf("/videos/%s?t=%.3f", c.SourceVideoID, float64(c.SourceStartUS)/1e6)
	}
	return s
}
