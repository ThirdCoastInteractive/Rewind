package templates

import (
	"encoding/json"
	"fmt"
	"strconv"
	"thirdcoast.systems/rewind/internal/stitch"
)

// StitchCaptionPresetOption is one caller-owned caption preset shown in the editor.
type StitchCaptionPresetOption struct {
	ID            string
	Name          string
	ShowCreatorID string
}

func captionPreviewSignals(revision int64, width, height int, style stitch.CaptionStyle, captionID string) string {
	style = captionPreviewInitialStyle(width, height, style)
	if width <= 0 {
		width = 1080
	}
	if height <= 0 {
		height = 1920
	}
	raw, err := json.Marshal(map[string]any{"revision": revision, "time_seconds": 0, "canvas_width": width, "canvas_height": height, "caption_ids_text": captionID, "caption": map[string]any{"preset_id": "", "preset_name": "", "max_chars_per_line": style.MaxCharsPerLine, "max_lines": style.MaxLines, "chunk_words": style.ChunkWords, "animation": style.Animation, "custom_style": style}})
	if err != nil {
		return fmt.Sprintf(`{"revision":%d}`, revision)
	}
	return string(raw)
}

func captionPreviewInitialStyle(width, height int, style stitch.CaptionStyle) stitch.CaptionStyle {
	if width <= 0 {
		width = 1080
	}
	if height <= 0 {
		height = 1920
	}
	newStyle := style.Font == ""
	if newStyle {
		style.Font = "Anton"
		style.SafeArea = true
	}
	if style.FontSize <= 0 {
		style.FontSize = 100
	}
	if style.Color == "" {
		style.Color = "#ffffff"
	}
	if style.Background == "" {
		style.Background = "#000000"
	}
	if newStyle {
		style.X = float64(width) / 2
		style.Y = float64(height) * .88
	}
	if style.OutlineColor == "" {
		style.OutlineColor = "#000000"
	}
	if style.HighlightColor == "" {
		style.HighlightColor = "#ffe600"
	}
	if style.HighlightBG == "" {
		style.HighlightBG = "#ffe600"
	}
	if style.Shadow.Color == "" {
		style.Shadow.Color = "#000000"
	}
	if style.LineHeight == 0 {
		style.LineHeight = 1.1
	}
	if style.MaxLines == 0 {
		style.MaxLines = 2
	}
	if style.MaxCharsPerLine == 0 {
		style.MaxCharsPerLine = 24
	}
	if style.ChunkWords == 0 {
		style.ChunkWords = 2
	}
	return style
}

func captionStyleNumber(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

func captionStyleInt(value int) string { return strconv.Itoa(value) }

func captionStyleFontAction(projectID, font string) string {
	return "$caption.custom_style.font = " + strconv.Quote(font) + "; @post('/api/stitch/projects/" + projectID + "/captions/preview')"
}

func captionStyleFontActive(font string) string {
	return "$caption.custom_style.font == " + strconv.Quote(font)
}

func captionPreviewAspect(width, height int) string {
	if width <= 0 || height <= 0 {
		width, height = 1080, 1920
	}
	return "aspect-ratio:" + strconv.Itoa(width) + " / " + strconv.Itoa(height)
}

func captionPreviewTeaserCanvas(width, height int) bool {
	if width < 90 || height < 160 {
		return false
	}
	ratio := float64(height) / float64(width)
	return ratio >= 1.6 && ratio <= 1.9
}
