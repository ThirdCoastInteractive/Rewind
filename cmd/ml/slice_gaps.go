package main

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

func sliceGap(c captions.Cue, opt censor.Options) bool {
	rich := censor.RichCue{Start: c.Start, End: c.End, Text: c.Text}
	for _, w := range c.Words {
		rich.Words = append(rich.Words, censor.RichWord{Text: w.Text, Start: &w.Start, End: &w.End, SourceMeasured: w.SourceMeasured})
	}
	return censor.CueNeedsAlignment(rich, opt)
}

// Work on unpublished Whisper output only. Forced alignment cannot restore
// speech that a stuck decoder skipped, or fix a phrase assigned to the wrong
// two-second cue. Read whole neighboring cues with fresh decoder context.
func retrySliceGaps(ctx context.Context, cues []captions.Cue, slice transcription.CaptionPlan, dir string, cfg whisperConfig, lang string, run captionSliceRunner) []captions.Cue {
	opt := censor.FromRuntime(ctx)
	opt.Enabled = true
	opt.Normalize()
	type region struct{ first, last int }
	var regions []region
	for i, c := range cues {
		if !sliceGap(c, opt) {
			continue
		}
		first, last := max(0, i-2), min(len(cues)-1, i+2)
		if n := len(regions); n > 0 && first <= regions[n-1].last {
			regions[n-1].last = last
		} else {
			regions = append(regions, region{first, last})
		}
	}
	// Bound extra audio and model calls even on pathological input. Leave
	// ambiguous cases for the normal timing-only worker.
	budget := min(240.0, (slice.End-slice.Start)*.30)
	calls := 0
	cfg.Prompt, cfg.ResetTextContext = "", true
	if lang != "" && lang != "und" {
		cfg.Language = lang
	}
	var out []captions.Cue
	cursor := 0
	for _, r := range regions {
		if ctx.Err() != nil || calls >= 8 {
			break
		}
		start, end := cues[r.first].Start, cues[r.last].End
		if start < 0 || end <= start || end > slice.End-slice.Start || end-start > budget ||
			(r.first > 0 && cues[r.first-1].End > start) || (r.last+1 < len(cues) && cues[r.last+1].Start < end) {
			continue
		}
		scratch, err := os.MkdirTemp(dir, "gap-")
		if err != nil {
			break
		}
		calls++
		budget -= end - start
		plan := transcription.CaptionPlan{Mode: transcription.CaptionSlice, Start: slice.Start + start, End: slice.Start + end}
		cfg.Stats = &whisperRunStats{}
		doc, _, err := run(ctx, plan, scratch, cfg, plan.Start)
		if err != nil || doc == nil {
			slog.Warn("Whisper passage retry unavailable", "start", plan.Start, "err", err)
			break
		}
		prior := cues[r.first : r.last+1]
		var fresh []captions.Cue
		for _, c := range doc.Cues {
			c = offsetRepairCue(c, start, end)
			if c.End <= c.Start || sliceGap(c, opt) {
				fresh = nil
				break
			}
			fresh = append(fresh, c)
		}
		if len(fresh) == 0 || checkRepairWordBounds(fresh, start, end) != nil ||
			transcription.RejectUnsafeReplacement(prior, fresh, start, end, opt) != nil ||
			len(strings.Fields(captions.PlainText(fresh)))*3 < len(strings.Fields(captions.PlainText(prior)))*2 {
			continue
		}
		slog.Info("Whisper passage recovered before publication", "start", plan.Start, "end", plan.End)
		out = append(out, cues[cursor:r.first]...)
		out = append(out, fresh...)
		cursor = r.last + 1
	}
	if cursor == 0 {
		return cues
	}
	return append(out, cues[cursor:]...)
}
