package stitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	xlanguage "golang.org/x/text/language"

	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
	stitchlang "thirdcoast.systems/rewind/pkg/utils/language"
)

// Use the same wire format and token aliases as playback and export.
type sourceImportCue = censor.RichCue
type sourceImportWord = censor.RichWord

func parseImportCues(raw json.RawMessage, storedText string) ([]sourceImportCue, error) {
	if cues, err := censor.LoadRich(raw); err == nil && len(cues) > 0 {
		return normalizeSourceImportCues(cues), nil
	}
	c, e := captions.CuesFromStoredTranscript(raw, storedText)
	if e != nil {
		return nil, e
	}
	out := make([]sourceImportCue, 0, len(c))
	for _, x := range c {
		cue := sourceImportCue{Start: x.Start, End: x.End, Text: x.Text}
		for _, w := range x.Words {
			cue.Words = append(cue.Words, sourceImportWord{Text: w.Text, Start: &w.Start, End: &w.End, SourceMeasured: w.SourceMeasured})
		}
		out = append(out, cue)
	}
	return normalizeSourceImportCues(out), nil
}

// normalizeSourceImportCues repairs unaligned rolling-caption flashes on the
// source clock before segment clipping. Verified word timing is left intact.
func normalizeSourceImportCues(cues []sourceImportCue) []sourceImportCue {
	ordered := make([]sourceImportCue, 0, len(cues))
	for _, cue := range cues {
		if math.IsNaN(cue.Start) || math.IsNaN(cue.End) || math.IsInf(cue.Start, 0) || math.IsInf(cue.End, 0) || cue.End <= cue.Start {
			continue
		}
		// YouTube places a speaker marker in the line but omits it from
		// the timed token. Keep the marker on the first displayed word.
		if len(cue.Words) > 0 && strings.HasPrefix(cue.Text, ">> ") && sourceWordsMatchText(cue.Words, cue.Text[3:]) {
			cue.Words = append([]sourceImportWord(nil), cue.Words...)
			cue.Words[0].Text = ">> " + strings.TrimSpace(cue.Words[0].Text)
		}
		ordered = append(ordered, cue)
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Start < ordered[j].Start })
	merged := make([]sourceImportCue, 0, len(ordered))
	for _, cue := range ordered {
		if len(merged) > 0 {
			prev := &merged[len(merged)-1]
			same := strings.Join(strings.Fields(prev.Text), " ") == strings.Join(strings.Fields(cue.Text), " ")
			if same && len(prev.Words) == 0 && len(cue.Words) == 0 && cue.Start <= prev.End+0.02 && (prev.End-prev.Start < 0.5 || cue.End-cue.Start < 0.5) {
				if cue.End > prev.End {
					prev.End = cue.End
				}
				continue
			}
		}
		merged = append(merged, cue)
	}
	out := make([]sourceImportCue, 0, len(merged))
	for i, cue := range merged {
		_, aligned := selectVerifiedImportWords(cue, int64(cue.Start*1e6), int64(cue.End*1e6))
		if cue.End-cue.Start < 0.5 && !aligned {
			end := cue.Start + 2
			if i+1 < len(merged) {
				// Equal starts leave no nonoverlapping interval for this flash.
				if merged[i+1].Start <= cue.Start {
					continue
				}
				end = math.Min(merged[i+1].Start, cue.Start+5)
			}
			if end-cue.Start < 0.3-1e-9 {
				continue
			}
			cue.End = end
			cue.Words = nil
		}
		out = append(out, cue)
	}
	return out
}

// importProjectTime maps an imported source timestamp onto the picture
// segment. Keep source references in source time for later alignment.
func importProjectTime(seg Segment, sourceUS int64) int64 {
	offset := sourceUS - seg.SourceInUS
	if rate := seg.sourceRate(); rate > 0 {
		offset = int64(math.Round(float64(offset) / rate))
	}
	return seg.StartUS + min(offset, seg.DurationUS)
}

// importCueBounds clips repaired source timing to one segment. Unaligned
// fragments shorter than 300ms cannot be read and are omitted after clipping.
func importCueBounds(c sourceImportCue, seg Segment) (int64, int64, bool) {
	start, end := int64(c.Start*1e6), int64(c.End*1e6)
	if start < seg.SourceInUS {
		start = seg.SourceInUS
	}
	span := seg.DurationUS
	if rate := seg.sourceRate(); rate > 0 {
		span = int64(math.Round(float64(span) * rate))
	}
	if limit := seg.SourceInUS + span; end > limit {
		end = limit
	}
	if end <= start {
		return 0, 0, false
	}
	if importProjectTime(seg, end)-importProjectTime(seg, start) < 300000 {
		if _, verified := selectVerifiedImportWords(c, start, end); !verified {
			return 0, 0, false
		}
	}
	return start, end, true
}

// selectVerifiedImportWords returns only complete source words inside the
// clipped cue bounds. A cue is considered aligned only when the source word
// sequence exactly accounts for its text; otherwise callers must keep the cue
// unaligned rather than manufacture timing for text that is not evidenced.
func selectVerifiedImportWords(c sourceImportCue, clipStartUS, clipEndUS int64) ([]sourceImportWord, bool) {
	if len(c.Words) == 0 || clipEndUS <= clipStartUS || !sourceWordsMatchText(c.Words, c.Text) {
		return nil, false
	}
	cueStartUS := int64(c.Start * 1e6)
	cueEndUS := int64(c.End * 1e6)
	if cueEndUS <= cueStartUS {
		return nil, false
	}
	selected := make([]sourceImportWord, 0, len(c.Words))
	var last int64 = -1
	for _, w := range c.Words {
		if w.Start == nil || w.End == nil {
			return nil, false
		}
		ws, we := int64(*w.Start*1e6), int64(*w.End*1e6)
		wordText := strings.TrimSpace(w.Text)
		if wordText == "" {
			wordText = strings.TrimSpace(w.Word)
		}
		if ws < cueStartUS || we > cueEndUS || we <= ws || ws < last || wordText == "" {
			return nil, false
		}
		last = we
		// Do not clip a word's timestamps. Keeping only words fully contained in
		// the visible cue interval preserves verified timing exactly.
		if ws >= clipStartUS && we <= clipEndUS {
			w.Text = wordText
			selected = append(selected, w)
		}
	}
	if len(selected) == 0 {
		return nil, false
	}
	return selected, true
}

func sourceWordsMatchText(words []sourceImportWord, text string) bool {
	parts := make([]string, 0, len(words))
	for _, w := range words {
		wordText := strings.TrimSpace(w.Text)
		if wordText == "" {
			wordText = strings.TrimSpace(w.Word)
		}
		if wordText == "" {
			return false
		}
		parts = append(parts, wordText)
	}
	return normalizeTeaserText(strings.Join(parts, " ")) == normalizeTeaserText(text)
}

func prepareImportOperations(ctx context.Context, tx pgx.Tx, owner pgtype.UUID, d Document, ops []Operation) ([]Operation, error) {
	ops = CanonicalizeOperationAliases(ops)
	if len(ops) > MaxExpandedOps {
		return nil, fmt.Errorf("stitch operation batch exceeds %d operations", MaxExpandedOps)
	}
	out := make([]Operation, 0, len(ops))
	for _, op := range ops {
		if op.Type == "style_teaser_captions" {
			if op.TeaserCaption == nil {
				return nil, errors.New("teaser caption options are required")
			}
			options := *op.TeaserCaption
			if options.PresetStyle == nil {
				styleName := strings.TrimSpace(options.Style)
				if len(styleName) >= len("preset:") && strings.EqualFold(styleName[:len("preset:")], "preset:") {
					name := strings.TrimSpace(styleName[len("preset:"):])
					if name == "" {
						return nil, errors.New("preset name is required after preset:")
					}
					preset, err := ResolveCaptionPreset(ctx, tx, owner, name, options.ShowCreatorID)
					if err != nil {
						return nil, err
					}
					options.PresetStyle = &preset
					options.Style = "basic"
				}
			}
			if err := ValidateTeaserCaptionOptions(options); err != nil {
				return nil, err
			}
			working := d
			if strings.TrimSpace(op.ImportSegmentID) != "" {
				lang := strings.TrimSpace(op.ImportLanguage)
				if lang == "" {
					lang = "en"
				}
				before := map[string]bool{}
				for _, c := range d.Captions {
					before[c.ID] = true
				}
				imported, err := prepareImportOperations(ctx, tx, owner, d, []Operation{{Type: "import_source_captions", TargetID: op.ImportSegmentID, Language: lang}})
				if err != nil {
					return nil, err
				}
				if len(imported) != 1 {
					return nil, errors.New("teaser caption import expansion failed")
				}
				var applyErr error
				working, _, applyErr = Apply(d, imported)
				if applyErr != nil {
					return nil, applyErr
				}
				out = append(out, imported...)
				if len(options.CaptionIDs) == 0 {
					for _, c := range working.Captions {
						if !before[c.ID] && c.SegmentID == op.ImportSegmentID && c.Language == lang {
							options.CaptionIDs = append(options.CaptionIDs, c.ID)
						}
					}
					if len(options.CaptionIDs) == 0 {
						for _, c := range working.Captions {
							if c.SegmentID == op.ImportSegmentID && c.Language == lang {
								options.CaptionIDs = append(options.CaptionIDs, c.ID)
							}
						}
					}
				}
			}
			formatted, err := StyleTeaserCaptions(working, options)
			if err != nil {
				return nil, err
			}
			styleOps := TeaserCaptionOperationsForDocument(working, formatted)
			styleOps = append(styleOps, CaptionAlignmentOperations(formatted, options)...)
			if len(out)+len(styleOps) > MaxExpandedOps {
				return nil, fmt.Errorf("teaser caption operation expansion exceeds %d operations", MaxExpandedOps)
			}
			out = append(out, styleOps...)
			continue
		}
		if op.Type != "import_source_captions" {
			out = append(out, op)
			continue
		}
		if len(op.Captions) > 0 {
			return nil, errors.New("import_source_captions does not accept captions")
		}
		var seg *Segment
		for i := range d.Segments {
			if d.Segments[i].ID == op.TargetID {
				seg = &d.Segments[i]
			}
		}
		if seg == nil {
			return nil, errors.New("segment not found")
		}
		vid, e := parseUUID(seg.VideoID)
		if e != nil {
			return nil, e
		}
		var cuesJSON, raw []byte
		if e = func() error {
			v, err := sqlcQueries(tx).ImportPrepareImportOperationsArgs(ctx, vid, stitchlang.Tag(xlanguage.Make(op.Language)))
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&cuesJSON, v.Cues); err != nil {
				return err
			}
			if err = sqlcAssign(&raw, v.Raw); err != nil {
				return err
			}
			return nil
		}(); e != nil {
			return nil, e
		}
		cues, e := parseImportCues(cuesJSON, string(raw))
		if e != nil {
			return nil, e
		}
		caps := make([]Caption, 0, len(cues))
		for _, c := range cues {
			start, end, usable := importCueBounds(c, *seg)
			if !usable {
				continue
			}
			dup := false
			for _, old := range d.Captions {
				if old.SegmentID == seg.ID && old.Language == op.Language && old.SourceVideoID == seg.VideoID && old.SourceStartUS == start && old.SourceEndUS == end {
					dup = true
				}
			}
			if !dup {
				cap := Caption{ID: newID(), SegmentID: seg.ID, Text: c.Text, Language: op.Language, StartUS: importProjectTime(*seg, start), EndUS: importProjectTime(*seg, end), SourceVideoID: seg.VideoID, SourceStartUS: start, SourceEndUS: end, Alignment: "unaligned"}
				selected, valid := selectVerifiedImportWords(c, start, end)
				if valid {
					parts := make([]string, 0, len(selected))
					for _, w := range selected {
						wordText := strings.TrimSpace(w.Text)
						if wordText == "" {
							wordText = strings.TrimSpace(w.Word)
						}
						ws, we := int64(*w.Start*1e6), int64(*w.End*1e6)
						parts = append(parts, wordText)
						cap.Words = append(cap.Words, Word{Text: wordText, StartUS: importProjectTime(*seg, ws), EndUS: importProjectTime(*seg, we)})
					}
					// A clipped cue contains a contiguous, evidenced subset of the
					// source words. Keep the original cue spelling when complete;
					// otherwise make the stored text match exactly those words.
					if len(selected) != len(c.Words) {
						cap.Text = strings.Join(parts, " ")
					}
					cap.Alignment = "valid"
				} else {
					cap.Words = nil
				}
				caps = append(caps, cap)
			}
		}
		out = append(out, Operation{Type: "import_captions", TargetID: seg.ID, Language: op.Language, Captions: caps, Group: &Group{ID: newID()}})
		if len(out) > MaxExpandedOps {
			return nil, fmt.Errorf("stitch operation expansion exceeds %d operations", MaxExpandedOps)
		}
	}
	return out, nil
}

// ImportCaptions commits a typed source-caption import request through the normal idempotent path.
func (s *Store) ImportCaptions(ctx context.Context, owner, project pgtype.UUID, expected int64, key string, actor Actor, segmentID, lang string) (Result, error) {
	return s.Commit(ctx, owner, project, expected, key, actor, "Import source captions", []Operation{{Type: "import_source_captions", TargetID: segmentID, Language: lang}})
}
