package stitch

import (
	"context"
	"math"
	"strings"
	"unicode"

	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
)

// ApplySourceTiming uses the same measured source words in the captions and
// censor pass. Only source-linked caption words matching the old time and
// token are moved. The document here is a playback/render copy.
func ApplySourceTiming(ctx context.Context, doc *Document, videoID string, source *wordalign.SourceMeasurements, cues []censor.RichCue, opt censor.Options, cuts []censor.Cut, wait bool) (bool, error) {
	if source == nil {
		return false, nil
	}
	type link struct {
		caption, word int
		cut           censor.Cut
		old           float64
	}
	links := map[int64][]link{}
	bySegment := map[string]censor.Cut{}
	for _, cut := range cuts {
		bySegment[cut.SegmentID] = cut
	}
	if doc != nil {
		for i, c := range doc.Captions {
			cut, ok := bySegment[c.SegmentID]
			if !ok || c.SourceVideoID != videoID {
				continue
			}
			for j, w := range c.Words {
				old := cut.SourceStart + (float64(w.StartUS)/1e6-cut.ExportStart)/cut.ExportScale()
				k := int64(math.Floor(old))
				links[k] = append(links[k], link{i, j, cut, old})
			}
		}
	}
	originals := map[int]Caption{}
	plain := map[int]bool{}
	pending := false
	for i, original := range cues {
		if ctx.Err() != nil {
			return pending, ctx.Err()
		}
		used := false
		for _, cut := range cuts {
			if cut.OverlapsSource(original.Start, original.End) {
				used = true
				break
			}
		}
		if !used {
			continue
		}
		var refs []link
		if len(links) > 0 && original.End >= original.Start && original.End-original.Start < 120 {
			for sec := int64(math.Floor(original.Start - .5)); sec <= int64(math.Floor(original.End+.5)); sec++ {
				refs = append(refs, links[sec]...)
			}
		}
		// A syntactically valid Whisper interval can still be on a different
		// syllable. Let the source cache check even fully timed flagged cues.
		hits := censor.WordHits([]censor.RichCue{original}, opt)
		if len(hits) == 0 && len(refs) == 0 {
			continue
		}
		measured, waiting, err := source.Apply(ctx, cues, i, opt, wait)
		if err != nil {
			return pending, err
		}
		pending = pending || waiting
		cues[i] = measured
		if len(measured.Words) != len(original.Words) {
			continue
		}
		for j, old := range original.Words {
			w := measured.Words[j]
			if old.Start == nil || (w.Start != nil && w.Start == old.Start) {
				continue
			}
			for _, r := range refs {
				c := &doc.Captions[r.caption]
				v := &c.Words[r.word]
				if math.Abs(*old.Start-r.old) > .035 || spokenToken(v.Text) != spokenToken(w.Text) {
					continue
				}
				if w.Start == nil || w.End == nil {
					plain[r.caption] = true
					continue
				}
				start := r.cut.ExportStart + (*w.Start-r.cut.SourceStart)*r.cut.ExportScale()
				end := r.cut.ExportStart + (*w.End-r.cut.SourceStart)*r.cut.ExportScale()
				if start < r.cut.ExportStart || end > r.cut.ExportStart+r.cut.Duration || end <= start {
					continue
				}
				if _, exists := originals[r.caption]; !exists {
					saved := *c
					originals[r.caption] = saved
					c.Words = append([]Word(nil), c.Words...)
					v = &c.Words[r.word]
				}
				v.StartUS = int64(math.Round(start * 1e6))
				v.EndUS = int64(math.Round(end * 1e6))
				if r.word == 0 {
					c.StartUS = v.StartUS
				}
				if r.word == len(c.Words)-1 {
					c.EndUS = v.EndUS
				}
			}
		}
	}
	for i, original := range originals {
		c := doc.Captions[i]
		end := c.StartUS
		for _, w := range c.Words {
			if w.StartUS < end || w.EndUS <= w.StartUS || w.EndUS > c.EndUS {
				doc.Captions[i] = original
				plain[i] = true
				break
			}
			end = w.EndUS
		}
	}
	for i := range plain {
		doc.Captions[i].Style.WordHighlight = false
	}
	return pending, nil
}

func spokenToken(s string) string {
	return strings.ToLower(strings.TrimFunc(strings.TrimSpace(s), unicode.IsPunct))
}
