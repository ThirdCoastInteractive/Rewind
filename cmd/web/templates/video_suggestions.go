package templates

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/a-h/templ"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

const (
	// SourceLayoutPreviewID is the crop preview morphed after Detect layout.
	SourceLayoutPreviewID = "source-layout-preview"
	// VideoChaptersPanelID is the chapters panel morphed after Suggest segments.
	VideoChaptersPanelID = "video-chapters-panel"
)

// LayoutCropView is one normalized crop in a preview that has not been saved.
type LayoutCropView struct {
	Name string
	X    float64
	Y    float64
	W    float64
	H    float64
}

// SourceLayoutPreviewView is the unsaved crop preview for the current playhead.
type SourceLayoutPreviewView struct {
	Timestamp float64
	Confident bool
	Crops     []LayoutCropView
	Message   string
}

// SegmentSuggestion is one talk, music, lyrics, credits, or ad-read range.
type SegmentSuggestion struct {
	Start float64
	End   float64
	Kind  string
}

var descriptionChapterClock = regexp.MustCompile(`^(?:(\d+):)?(\d+):(\d{2})(?:\.\d+)?$`)

// chaptersMissing reports that this video has no chapter list in its metadata
// or description. Context windows are not on the watch page model.
func chaptersMissing(video VideoDetail) bool {
	return !infoHasChapters(video.Info.RawJSON()) && !descriptionHasChapterLines(video.Description)
}

func infoHasChapters(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	var env struct {
		Chapters []struct {
			Title string `json:"title"`
		} `json:"chapters"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return false
	}
	for _, chapter := range env.Chapters {
		if strings.TrimSpace(chapter.Title) != "" {
			return true
		}
	}
	return false
}

func descriptionHasChapterLines(desc string) bool {
	for _, line := range strings.Split(desc, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && descriptionChapterClock.MatchString(fields[0]) {
			return true
		}
	}
	return false
}

func detectLayoutPost(videoID string) string {
	return fmt.Sprintf("@post('/api/videos/%s/source-layout/detect', {filterSignals:{include:/^$/}, retry:'never', contentType:'json', payload:{timestamp:(function(){var v=document.getElementById('videoPlayer');return v&&Number.isFinite(v.currentTime)?v.currentTime:0})()}})", videoID)
}

func suggestSegmentsPost(videoID string) string {
	return fmt.Sprintf("@post('/api/videos/%s/show-segments/suggest', {filterSignals:{include:/^$/}, retry:'never'})", videoID)
}

// DetectLayoutControls is the Detect layout button and the empty crop slot.
func DetectLayoutControls(videoID string) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		var b strings.Builder
		b.WriteString(`<div class="inline-flex flex-wrap items-center gap-2" data-signals__ifmissing="{layoutDetect: false}">`)
		b.WriteString(`<button type="button" class="ui-button ui-button-ghost ui-button-sm" title="Detect host and screen crops from stored faces at the current time. Nothing is saved." data-indicator:layout-detect data-attr:disabled="$layoutDetect" data-attr:aria-busy="$layoutDetect" data-on:click="`)
		b.WriteString(templ.EscapeString(detectLayoutPost(videoID)))
		b.WriteString(`"><span data-show="$layoutDetect" style="display:none">Detecting…</span><span data-show="!$layoutDetect">Detect layout</span></button>`)
		b.WriteString(`<div id="`)
		b.WriteString(SourceLayoutPreviewID)
		b.WriteString(`"></div></div>`)
		_, err := io.WriteString(w, b.String())
		return err
	})
}

// SourceLayoutPreview is the crop preview morphed into #source-layout-preview.
func SourceLayoutPreview(view SourceLayoutPreviewView) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		var b strings.Builder
		b.WriteString(`<div id="`)
		b.WriteString(SourceLayoutPreviewID)
		b.WriteString(`" role="status" class="flex items-center gap-2 text-xs font-sans">`)
		if view.Message != "" || len(view.Crops) == 0 {
			b.WriteString(`<p class="text-muted">`)
			msg := view.Message
			if msg == "" {
				msg = "No crops."
			}
			b.WriteString(templ.EscapeString(msg))
			b.WriteString(`</p>`)
		} else {
			b.WriteString(`<div class="relative shrink-0 border border-white/40 bg-black" style="width:7rem;aspect-ratio:16/9">`)
			for _, crop := range view.Crops {
				b.WriteString(`<div class="absolute overflow-hidden border border-white text-[10px] leading-none" style="`)
				b.WriteString(cropBoxStyle(crop))
				b.WriteString(`">`)
				b.WriteString(templ.EscapeString(cropLabel(crop.Name)))
				b.WriteString(`</div>`)
			}
			b.WriteString(`</div><p class="text-muted max-w-48">`)
			b.WriteString(templ.EscapeString(layoutPreviewStatus(view)))
			b.WriteString(`</p>`)
		}
		b.WriteString(`</div>`)
		_, err := io.WriteString(w, b.String())
		return err
	})
}

func layoutPreviewStatus(view SourceLayoutPreviewView) string {
	when := format.Duration(view.Timestamp)
	if view.Confident {
		return "Not saved. Stored faces at " + when + "."
	}
	return "Not saved. Stored faces at " + when + " did not agree."
}

func cropLabel(name string) string {
	switch name {
	case "screen":
		return "Screen"
	case "host":
		return "Host"
	case "host_a":
		return "Host A"
	case "host_b":
		return "Host B"
	default:
		name = strings.TrimSpace(name)
		if name == "" {
			return "Crop"
		}
		return name
	}
}

func cropBoxStyle(crop LayoutCropView) string {
	return fmt.Sprintf("left:%.2f%%;top:%.2f%%;width:%.2f%%;height:%.2f%%", clampPct(crop.X*100), clampPct(crop.Y*100), clampPct(crop.W*100), clampPct(crop.H*100))
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// VideoChaptersPanel is the chapters block before a suggestion. It has no list.
func VideoChaptersPanel(videoID string, showSuggest bool) templ.Component {
	return videoChaptersPanel(videoID, showSuggest, nil, "")
}

// VideoChaptersPanelResult is the same panel after Suggest segments.
func VideoChaptersPanelResult(videoID string, items []SegmentSuggestion, note string) templ.Component {
	return videoChaptersPanel(videoID, true, items, note)
}

func videoChaptersPanel(videoID string, showSuggest bool, items []SegmentSuggestion, note string) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		live, _ := ctx.Value(ctxkeys.LiveProduct).(bool)
		var b strings.Builder
		b.WriteString(`<div id="`)
		b.WriteString(VideoChaptersPanelID)
		b.WriteString(`" data-signals__ifmissing="{segmentSuggest: false}">`)
		if !live {
			b.WriteString(`<p class="text-xs font-sans text-muted mb-3">Select a time to jump to a chapter or marker. Only SponsorBlock skip segments are skipped automatically.</p>`)
		}
		if showSuggest {
			b.WriteString(`<button type="button" class="ui-button ui-button-ghost ui-button-sm" title="Suggest talk, music, lyrics, credits, and ad reads. Nothing is cut or rendered." data-indicator:segment-suggest data-attr:disabled="$segmentSuggest" data-attr:aria-busy="$segmentSuggest" data-on:click="`)
			b.WriteString(templ.EscapeString(suggestSegmentsPost(videoID)))
			b.WriteString(`"><span data-show="$segmentSuggest" style="display:none">Suggesting…</span><span data-show="!$segmentSuggest">Suggest segments</span></button>`)
		}
		if len(items) > 0 {
			b.WriteString(`<ul class="mt-3 space-y-1 text-xs font-sans">`)
			for _, item := range items {
				b.WriteString(`<li class="flex flex-wrap items-baseline gap-2"><button type="button" class="font-mono text-white/80" onclick="window.seekToTime(`)
				b.WriteString(fmt.Sprintf("%g", item.Start))
				b.WriteString(`)">`)
				b.WriteString(templ.EscapeString(format.Duration(item.Start)))
				b.WriteString(`</button><span>`)
				b.WriteString(templ.EscapeString(segmentKindLabel(item.Kind)))
				b.WriteString(`</span><span class="text-muted">`)
				b.WriteString(templ.EscapeString(format.Duration(item.Start) + "–" + format.Duration(item.End)))
				b.WriteString(`</span></li>`)
			}
			b.WriteString(`</ul>`)
		}
		if note != "" {
			b.WriteString(`<p class="mt-3 text-xs font-sans text-muted" role="status">`)
			b.WriteString(templ.EscapeString(note))
			b.WriteString(`</p>`)
		}
		if len(items) > 0 || note != "" {
			b.WriteString(`<p class="mt-2 text-xs font-sans text-muted">Suggestion only. Nothing is cut or rendered.</p>`)
		}
		b.WriteString(`</div>`)
		_, err := io.WriteString(w, b.String())
		return err
	})
}

func segmentKindLabel(kind string) string {
	switch kind {
	case "talk":
		return "Talk"
	case "music":
		return "Music"
	case "lyrics":
		return "Lyrics"
	case "credits":
		return "Credits"
	case "ad_read":
		return "Ad read"
	default:
		kind = strings.TrimSpace(kind)
		if kind == "" {
			return "Range"
		}
		return kind
	}
}
