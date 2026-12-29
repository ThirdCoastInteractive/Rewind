package encode

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

// CompileCanonicalCaptions produces a deterministic caption sidecar for an
// immutable document. Times remain on the project timeline; the renderer can
// offset them when rendering a range.
func CompileCanonicalCaptions(d stitch.Document, format string, wordHighlight bool) (string, error) {
	if format != "srt" && format != "vtt" && format != "ass" {
		return "", fmt.Errorf("unsupported caption format %q", format)
	}
	if format == "ass" {
		for _, c := range d.Captions {
			if c.Style.WordHighlight && (c.Alignment != "valid" || len(c.Words) == 0) {
				return "", fmt.Errorf("caption %q has pending word alignment", c.ID)
			}
		}
	}
	var b strings.Builder
	if format == "vtt" {
		b.WriteString("WEBVTT\n\n")
	} else if format == "ass" {
		writeASSHeader(&b, d)
	}
	for i, c := range d.Captions {
		if format == "ass" && wordHighlight {
			c.Style.WordHighlight = true
		}
		if c.EndUS <= c.StartUS || c.Text == "" {
			continue
		}
		visible := captionText(c)
		if c.Style.MaxLines > 0 && len(strings.Split(visible, "\n")) > c.Style.MaxLines {
			return "", fmt.Errorf("caption %q exceeds max_lines %d; split it before rendering", c.ID, c.Style.MaxLines)
		}
		if c.Style.WordHighlight && visible != c.Text && !(c.Style.Uppercase && visible == strings.ToUpper(c.Text)) {
			return "", fmt.Errorf("word-highlight caption %q cannot be wrapped without changing word timings", c.ID)
		}
		switch format {
		case "srt":
			fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", i+1, srtTime(c.StartUS), srtTime(c.EndUS), captionText(c))
		case "vtt":
			fmt.Fprintf(&b, "%s --> %s\n%s\n\n", vttTime(c.StartUS), vttTime(c.EndUS), captionText(c))
		case "ass":
			if c.Style.WordHighlight {
				c.Style.Font = resolvedCaptionFont(c, d)
				if err := writeWordASS(&b, c, d.Width, d.Height); err != nil {
					return "", err
				}
			} else {
				style := c.Style
				style.Font = resolvedCaptionFont(c, d)
				writeStyledDialogue(&b, c, style, c.StartUS, c.EndUS, captionText(c), d.Width, d.Height, false)
			}
		}
	}
	return b.String(), nil
}

func applyCanonicalWordHighlight(d stitch.Document, options stitch.RenderOptions) (stitch.Document, bool) {
	if !options.HasWordHighlightOverride() {
		return d, options.WordHighlight
	}
	d.Captions = append([]stitch.Caption(nil), d.Captions...)
	for i := range d.Captions {
		d.Captions[i].Style.WordHighlight = options.WordHighlight
	}
	return d, false
}

func captionText(c stitch.Caption) string {
	text := strings.ReplaceAll(c.Text, "\r\n", "\n")
	if c.Style.Uppercase {
		text = strings.ToUpper(text)
	}
	maxChars := c.Style.MaxCharsPerLine
	lines := strings.Split(text, "\n")
	if maxChars > 0 {
		var wrapped []string
		for _, line := range lines {
			wrapped = append(wrapped, wrapASSLine(line, maxChars)...)
		}
		lines = wrapped
	}
	return strings.Join(lines, "\n")
}

func wrapASSLine(text string, max int) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{""}
	}
	lines := []string{}
	line := ""
	for _, word := range words {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > max {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

func writeStyledDialogue(b *strings.Builder, c stitch.Caption, style stitch.CaptionStyle, start, end int64, text string, width, height int, escaped bool) {
	writeStyledDialogueAligned(b, c, style, start, end, text, width, height, escaped, nil)
}

func writeStyledDialogueAligned(b *strings.Builder, c stitch.Caption, style stitch.CaptionStyle, start, end int64, text string, width, height int, escaped bool, centered *bool) {
	if !escaped && strings.Contains(text, "\n") {
		lines := strings.Split(text, "\n")
		fontSize := style.FontSize
		if fontSize <= 0 {
			fontSize = 48
		}
		lineHeight := fontSize * 1.2
		if style.LineHeight > 0 {
			lineHeight = fontSize * style.LineHeight
		}
		baseX, baseY := style.X, style.Y
		if !style.PositionSet && baseX == 0 {
			baseX = float64(width) / 2
		}
		if !style.PositionSet && baseY == 0 {
			baseY = float64(height) - 48
		}
		centered := stitch.CaptionUsesCenterAlignment(height, baseY)
		for i, line := range lines {
			row := style
			row.X = baseX
			row.Y = baseY
			if centered {
				row.Y += (float64(i) - float64(len(lines)-1)/2) * lineHeight
			} else {
				row.Y += float64(i-len(lines)+1) * lineHeight
			}
			writeStyledDialogue(b, c, row, start, end, line, width, height, false)
		}
		return
	}
	if !escaped {
		text = assEscape(text)
	}
	if style.Shadow.Blur > 0 || style.Shadow.DX != 0 || style.Shadow.DY != 0 {
		shadow := style
		shadow.Shadow = stitch.CaptionShadow{}
		shadow.OutlineLayers = nil
		fmt.Fprintf(b, "Dialogue: 0,%s,%s,%s,,0,0,0,,{\\1a&HFF&\\3a&HFF&\\4c%s\\4a&H00&\\xshad%.2f\\yshad%.2f\\blur%.2f}%s%s\n", assTimeUS(start), assTimeUS(end), assCaptionStyleName(shadow), assColor(maxString(style.Shadow.Color, "#000000")), style.Shadow.DX, style.Shadow.DY, style.Shadow.Blur, assStyleAligned(shadow, width, height, centered), text)
	}
	if len(style.OutlineLayers) > 0 {
		for i := len(style.OutlineLayers) - 1; i >= 0; i-- {
			layer := style
			layer.OutlineColor = style.OutlineLayers[i].Color
			layer.OutlineWidth = style.OutlineLayers[i].Width
			layer.OutlineLayers = nil
			layer.Color = "#000000"
			fmt.Fprintf(b, "Dialogue: 0,%s,%s,%s,,0,0,0,,{\\1a&HFF&}%s%s\n", assTimeUS(start), assTimeUS(end), assCaptionStyleName(layer), assStyleAligned(layer, width, height, centered), text)
		}
	}
	fmt.Fprintf(b, "Dialogue: 1,%s,%s,%s,,0,0,0,,%s%s\n", assTimeUS(start), assTimeUS(end), assCaptionStyleName(style), assStyleAligned(style, width, height, centered), text)
}

func srtTime(us int64) string {
	return fmt.Sprintf("%02d:%02d:%02d,%03d", us/3_600_000_000, (us/60_000_000)%60, (us/1_000_000)%60, (us/1000)%1000)
}
func vttTime(us int64) string { return strings.Replace(srtTime(us), ",", ".", 1) }
func assTimeUS(us int64) string {
	return fmt.Sprintf("%d:%02d:%02d.%02d", us/3_600_000_000, (us/60_000_000)%60, (us/1_000_000)%60, (us/10_000)%100)
}

func writeASSHeader(b *strings.Builder, d stitch.Document) {
	font := strings.TrimSpace(d.Settings.CaptionFont)
	if font == "" {
		font = "Tomorrow"
	}
	fmt.Fprintf(b, "[Script Info]\nScriptType: v4.00+\nPlayResX: %d\nPlayResY: %d\n\n", d.Width, d.Height)
	b.WriteString("[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	fmt.Fprintf(b, "Style: Default,%s,48,&H00FFFFFF,&H00FFFFFF,&H00000000,&H80000000,0,0,0,0,100,100,0,0,1,0,0,2,24,24,24,1\nStyle: Box,%s,48,&H00FFFFFF,&H00FFFFFF,&H00000000,&H80000000,0,0,0,0,100,100,0,0,3,0,0,2,24,24,24,1\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n", font, font)
}

func resolvedCaptionFont(c stitch.Caption, d stitch.Document) string {
	if family := strings.TrimSpace(c.Style.Font); family != "" {
		return stitch.CanonicalCaptionFont(family)
	}
	if family := strings.TrimSpace(d.Settings.CaptionFont); family != "" {
		return stitch.CanonicalCaptionFont(family)
	}
	return "Tomorrow"
}

func assStyle(s stitch.CaptionStyle, width, height int) string {
	return assStyleAligned(s, width, height, nil)
}

func assStyleAligned(s stitch.CaptionStyle, width, height int, centeredOverride *bool) string {
	var tags []string
	if s.Font != "" {
		family := s.Font
		if s.Bold && strings.EqualFold(strings.TrimSpace(family), "Montserrat") {
			family = "Montserrat ExtraBold"
		}
		tags = append(tags, "\\fn"+assEscapeTag(family))
	}
	if s.FontSize > 0 {
		tags = append(tags, "\\fs"+strconv.Itoa(int(s.FontSize)))
	}
	if s.Color != "" {
		tags = append(tags, "\\c"+assColor(s.Color))
	}
	outlineWidth := s.OutlineWidth
	outlineColor := strings.TrimSpace(s.OutlineColor)
	if outlineColor != "" {
		tags = append(tags, "\\3c"+assColor(outlineColor))
	}
	// Explicit zero must override the ASS style header's default outline.
	tags = append(tags, "\\bord"+strconv.FormatFloat(outlineWidth, 'f', -1, 64))
	if s.Bold {
		tags = append(tags, "\\b1")
	}
	if s.Italic {
		tags = append(tags, "\\i1")
	}
	if s.LetterSpacing != 0 {
		tags = append(tags, "\\fsp"+strconv.FormatFloat(s.LetterSpacing, 'f', -1, 64))
	}
	if s.Animation == "fade" {
		tags = append(tags, "\\fad(150,150)")
	}
	if s.Animation == "pop" || s.Animation == "scale" {
		tags = append(tags, "\\fscx130\\fscy130\\t(0,120,\\fscx100\\fscy100)")
	}
	if s.Animation == "bounce" {
		tags = append(tags, "\\fscx95\\fscy95\\t(0,100,\\fscx105\\fscy105)\\t(100,220,\\fscx100\\fscy100)")
	}
	if s.Background != "" {
		tags = append(tags, "\\4c"+assColor(s.Background), "\\4a&H00&", "\\3c"+assColor(s.Background), "\\bord1")
	}
	x, y := s.X, s.Y
	centered := stitch.CaptionUsesCenterAlignment(height, y)
	if !s.PositionSet && x == 0 && y == 0 {
		x, y = float64(width)/2, float64(height)-48
		centered = false
	}
	if s.SafeArea {
		x = clamp(x, float64(width)*.1, float64(width)*.9)
		y = clamp(y, float64(height)*.1, float64(height)*.9)
		centered = stitch.CaptionUsesCenterAlignment(height, y)
	}
	if centeredOverride != nil {
		centered = *centeredOverride
	}
	align := "\\an2"
	if centered {
		// Seam and center anchors sit on the point. \an2 would pin the baseline there.
		align = "\\an5"
	}
	if s.Animation == "bounce" {
		tags = append(tags, align, fmt.Sprintf("\\move(%.0f,%.0f,%.0f,%.0f,0,180)", x, y+max(18, s.FontSize*.45), x, y))
	} else {
		tags = append(tags, align, fmt.Sprintf("\\pos(%.0f,%.0f)", x, y))
	}
	if len(tags) == 0 {
		return ""
	}
	return "{" + strings.Join(tags, "") + "}"
}

func assCaptionStyleName(s stitch.CaptionStyle) string {
	if s.Background != "" {
		return "Box"
	}
	return "Default"
}

func writeWordASS(b *strings.Builder, c stitch.Caption, width, height int) error {
	if c.Style.Uppercase {
		c.Text = strings.ToUpper(c.Text)
		c.Words = append([]stitch.Word(nil), c.Words...)
		for i := range c.Words {
			c.Words[i].Text = strings.ToUpper(c.Words[i].Text)
		}
	}
	if c.Alignment != "valid" || len(c.Words) == 0 {
		return fmt.Errorf("caption %q has pending word alignment", c.ID)
	}
	for _, w := range c.Words {
		if w.StartUS < c.StartUS || w.EndUS <= w.StartUS || w.EndUS > c.EndUS || w.Text == "" {
			return fmt.Errorf("caption %q has invalid word timing", c.ID)
		}
		if !strings.Contains(c.Text, w.Text) {
			return fmt.Errorf("caption %q word %q cannot be aligned", c.ID, w.Text)
		}
	}
	// Emit non-overlapping intervals so the full caption remains visible during
	// pauses while only the active word receives the highlight colour.
	for i, w := range c.Words {
		start := c.StartUS
		if i > 0 {
			start = c.Words[i-1].EndUS
		}
		if start < w.StartUS {
			writeWordDialogue(b, c, start, w.StartUS, -1, width, height)
		}
		writeWordDialogue(b, c, w.StartUS, w.EndUS, i, width, height)
	}
	if end := c.Words[len(c.Words)-1].EndUS; end < c.EndUS {
		writeWordDialogue(b, c, end, c.EndUS, -1, width, height)
	}
	return nil
}

func writeWordDialogue(b *strings.Builder, c stitch.Caption, start, end int64, active, width, height int) {
	if end <= start {
		return
	}
	rows := strings.Split(c.Text, "\n")
	rowWords := make([][]stitch.Word, len(rows))
	rowActiveStart := make([]int, len(rows))
	rowActiveEnd := make([]int, len(rows))
	for i := range rowActiveStart {
		rowActiveStart[i], rowActiveEnd[i] = -1, -1
	}
	groupStart, groupEnd := active, active+1
	if active >= 0 && c.Style.ChunkWords > 0 {
		groupStart = active / c.Style.ChunkWords * c.Style.ChunkWords
		groupEnd = min(len(c.Words), groupStart+c.Style.ChunkWords)
	}
	pos := 0
	for i, w := range c.Words {
		rel := strings.Index(c.Text[pos:], w.Text)
		if rel < 0 {
			return
		}
		pos += rel
		row := strings.Count(c.Text[:pos], "\n")
		if row < 0 || row >= len(rows) {
			return
		}
		rowWords[row] = append(rowWords[row], w)
		if active >= 0 && i >= groupStart && i < groupEnd {
			local := len(rowWords[row]) - 1
			if rowActiveStart[row] < 0 {
				rowActiveStart[row] = local
			}
			rowActiveEnd[row] = local + 1
		}
		pos += len(w.Text)
	}
	baseX, baseY, centered := captionAnchor(c.Style, width, height)
	_ = baseX
	lineHeight := c.Style.FontSize * 1.2
	if c.Style.FontSize <= 0 {
		lineHeight = 48 * 1.2
	}
	if c.Style.LineHeight > 0 {
		lineHeight = c.Style.FontSize * c.Style.LineHeight
	}
	for i, line := range rows {
		row := c
		row.Text = line
		row.Words = rowWords[i]
		row.Alignment = "valid"
		row.Style = c.Style
		if centered {
			row.Style.Y = baseY + (float64(i)-float64(len(rows)-1)/2)*lineHeight
		} else {
			row.Style.Y = baseY + float64(i-len(rows)+1)*lineHeight
		}
		rowActiveFirst, rowActiveAfter := rowActiveStart[i], rowActiveEnd[i]
		text := assEscape(line)
		if len(row.Words) > 0 {
			text = wordHighlightedText(line, row.Words, rowActiveFirst, rowActiveAfter, row.Style.HighlightColor)
		}
		if c.Style.HighlightMode == "box" && rowActiveFirst >= 0 {
			writeHighlightBoxDialogue(b, row, rowActiveFirst, rowActiveAfter, start, end, width, height, centered)
		}
		writeStyledDialogueAligned(b, row, row.Style, start, end, text, width, height, true, &centered)
	}
}

func writeHighlightBoxDialogue(b *strings.Builder, c stitch.Caption, activeStart, activeEnd int, start, end int64, width, height int, centeredOverride ...bool) {
	if activeStart < 0 || activeEnd <= activeStart || activeEnd > len(c.Words) {
		return
	}
	pos := captionWordOffset(c.Text, c.Words, activeStart)
	if pos < 0 {
		return
	}
	last := activeEnd - 1
	lastPos := captionWordOffset(c.Text, c.Words, last)
	if lastPos < 0 {
		return
	}
	needle := c.Text[pos : lastPos+len(c.Words[last].Text)]
	lineStart := strings.LastIndex(c.Text[:pos], "\n") + 1
	lineEnd := strings.Index(c.Text[pos:], "\n")
	if lineEnd < 0 {
		lineEnd = len(c.Text)
	} else {
		lineEnd += pos
	}
	line := c.Text[lineStart:lineEnd]
	prefix := c.Text[lineStart:pos]
	fs := c.Style.FontSize
	if fs <= 0 {
		fs = 48
	}
	style := c.Style
	baseX, baseY, centered := captionAnchor(style, width, height)
	if len(centeredOverride) > 0 {
		centered = centeredOverride[0]
	}
	lineHeight := fs * 1.2
	if style.LineHeight > 0 {
		lineHeight = fs * style.LineHeight
	}
	lineIndex := strings.Count(c.Text[:lineStart], "\n")
	rowOffset := (float64(lineIndex) - float64(strings.Count(c.Text, "\n"))/2) * lineHeight
	if !centered {
		rowOffset = -float64(strings.Count(c.Text, "\n")-lineIndex) * lineHeight
	}
	lineWidth := captionTextWidth(style, line, fs)
	prefixWidth := captionTextWidth(style, prefix, fs)
	x0 := baseX - lineWidth/2 + prefixWidth
	y := baseY + rowOffset
	if centered {
		y -= fs * .6
	} else {
		y -= fs * 1.05
	}
	boxW := captionTextWidth(style, needle, fs)
	pad := fs * .08
	boxH := fs * 1.15
	background := maxString(c.Style.HighlightBG, "#ffe600")
	draw := fmt.Sprintf("{\\an7\\pos(%.1f,%.1f)\\p1\\1c%s\\bord0}m 0 0 l %.1f 0 l %.1f %.1f l 0 %.1f{\\p0}", x0-pad, y-pad, assColor(background), boxW+2*pad, boxW+2*pad, boxH, boxH)
	fmt.Fprintf(b, "Dialogue: 0,%s,%s,Default,,0,0,0,,%s\n", assTimeUS(start), assTimeUS(end), draw)
}

func captionWordOffset(text string, words []stitch.Word, active int) int {
	pos := 0
	for i, w := range words {
		n := strings.Index(text[pos:], w.Text)
		if n < 0 {
			return -1
		}
		pos += n
		if i == active {
			return pos
		}
		pos += len(w.Text)
	}
	return -1
}

func captionAnchor(s stitch.CaptionStyle, width, height int) (float64, float64, bool) {
	x, y := s.X, s.Y
	centered := stitch.CaptionUsesCenterAlignment(height, y)
	if !s.PositionSet && x == 0 && y == 0 {
		x, y = float64(width)/2, float64(height)-48
		centered = false
	}
	if s.SafeArea {
		x = clamp(x, float64(width)*.1, float64(width)*.9)
		y = clamp(y, float64(height)*.1, float64(height)*.9)
		centered = stitch.CaptionUsesCenterAlignment(height, y)
	}
	return x, y, centered
}

// captionTextWidth uses the selected installed TTF's actual advances, then
// applies ASS letter spacing in script pixels for each inter-glyph gap.
func captionTextWidth(s stitch.CaptionStyle, text string, size float64) float64 {
	path := typefaces.File(s.Font, s.Bold)
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			if parsed, err := opentype.Parse(data); err == nil {
				if face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone}); err == nil {
					defer face.Close()
					advance := font.MeasureString(face, text).Round()
					return float64(advance) + float64(max(0, utf8.RuneCountInString(text)-1))*s.LetterSpacing
				}
			}
		}
	}
	return float64(utf8.RuneCountInString(text))*size*.6 + float64(max(0, utf8.RuneCountInString(text)-1))*s.LetterSpacing
}

func wordHighlightedText(full string, words []stitch.Word, activeStart, activeEnd int, highlight string) string {
	var out strings.Builder
	pos := 0
	for i, w := range words {
		idx := strings.Index(full[pos:], w.Text)
		if idx < 0 {
			return ""
		}
		idx += pos
		out.WriteString(assEscape(full[pos:idx]))
		if i == activeStart {
			if highlight == "" {
				highlight = "#ffff00"
			}
			out.WriteString("{\\c" + assColor(highlight) + "}")
		}
		out.WriteString(assEscape(full[idx : idx+len(w.Text)]))
		if i == activeEnd-1 {
			out.WriteString("{\\c}")
		}
		pos = idx + len(w.Text)
	}
	out.WriteString(assEscape(full[pos:]))
	return out.String()
}

func assEscape(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "{", `\{`)
	s = strings.ReplaceAll(s, "}", `\}`)
	s = strings.ReplaceAll(s, "\r\n", `\N`)
	s = strings.ReplaceAll(s, "\n", `\N`)
	return s
}
func assEscapeTag(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "{", ""), "}", "")
}
func assColor(s string) string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 6 {
		return "&H00" + s[4:6] + s[2:4] + s[0:2]
	}
	return s
}
