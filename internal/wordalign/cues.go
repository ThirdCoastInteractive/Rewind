// Package wordalign timestamps existing transcript cues with WhisperX.
// The ML worker calls this package directly. ml.Dockerfile does not copy
// internal/stitch, so a stitch editor change does not rebuild that image.
package wordalign

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/sync/errgroup"
	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// Transcript is one source video's saved cues. Align lists the cue indexes
// that still need word times. Aligned is the cue JSON after a successful pass.
type Transcript struct {
	VideoID    string
	Path       string
	StoredLang string
	storedText string
	sourceKind string
	rawVTT     string
	Lang       string
	MediaStamp string
	ID         pgtype.UUID
	BaseRaw    []byte
	Aligned    []byte
	Cues       []censor.RichCue
	Align      map[int]struct{}
}

// Aligner forces one cue window onto the source audio.
type Aligner interface {
	Align(context.Context, alignment.Request) (alignment.Result, error)
}

type partialAligner interface {
	AlignPartial(context.Context, alignment.Request) (alignment.Result, error)
}

var (
	ErrUnconfirmedWord   = errors.New("word alignment could not verify the stored occurrence")
	maskedSurfacePattern = regexp.MustCompile(`(?:[*#_@$]+[\pL\pN]+(?:[*#_@$!\-]*[\pL\pN]*)*|[\pL\pN]+(?:[*#_@$!\-]+[\pL\pN]+)+[*#_@$]*|[\pL\pN]+[*#_@$]+|[\pL]*\d+[\pL][\pL\pN]*|[\pL]+[\pL\pN]*\d+[\pL\pN]*)`)
)

type alignmentSurface struct {
	tokenIndex int
	text       string
}

// CueEvidence binds a forced-alignment receipt to the cue and source file.
func CueEvidence(cue map[string]json.RawMessage, path, lang, stamp string) string {
	fields := map[string]any{}
	for _, key := range []string{"text", "start", "end", "words"} {
		var value any
		_ = json.Unmarshal(cue[key], &value)
		fields[key] = value
	}
	raw, _ := json.Marshal(fields)
	return fmt.Sprintf("whisperx-source-v2:%x", sha256.Sum256(append([]byte(path+"\x00"+lang+"\x00"+stamp+"\x00"), raw...)))
}

// CueContext anchors a short cue with the neighboring phrases. Only the
// target cue is written back. The return values are the joined text, the
// context start and end, the token prefix before the target, and the
// target token count.
func CueContext(cues []censor.RichCue, index int, options censor.Options) (string, float64, float64, int, int) {
	return buildCueContext(cues, index, options, false)
}

func cueExpandedContext(cues []censor.RichCue, index int, options censor.Options) (string, float64, float64, int, int, bool) {
	text, start, end, prefix, count := buildCueContext(cues, index, options, true)
	baseText, baseStart, baseEnd, basePrefix, baseCount := buildCueContext(cues, index, options, false)
	expanded := text != baseText || start != baseStart || end != baseEnd || prefix != basePrefix || count != baseCount
	return text, start, end, prefix, count, expanded
}

func buildCueContext(cues []censor.RichCue, index int, options censor.Options, expand bool) (string, float64, float64, int, int) {
	cue := cues[index]
	tokens := func(text string) int {
		canonical, _ := prepareCensorAlignmentText(text, options)
		return alignment.TokenCount(canonical)
	}
	count := tokens(cue.Text)
	first, last := index, index
	maxGap := 1.25
	if expand {
		maxGap = 2.5
	}
	if count <= 3 || expand {
		first, last = neighborBounds(cues, index, maxGap)
	}
	parts := []string{}
	prefix := 0
	for i := first; i <= last; i++ {
		parts = append(parts, cues[i].Text)
		if i < index {
			prefix += tokens(cues[i].Text)
		}
	}
	return strings.Join(parts, " "), cues[first].Start, cues[last].End, prefix, count
}

func neighborBounds(cues []censor.RichCue, index int, maxGap float64) (int, int) {
	first, last := index, index
	cue := cues[index]
	if index > 0 && cue.Start-cues[index-1].End <= maxGap && cue.End-cues[index-1].Start < 110 {
		first--
	}
	if index+1 < len(cues) && cues[index+1].Start-cue.End <= maxGap && cues[index+1].End-cues[first].Start < 110 {
		last++
	}
	return first, last
}

// AlignCues writes word times for transcript.Align and leaves every cue's
// text unchanged. The caller chooses the aligner.
func AlignCues(ctx context.Context, aligner Aligner, transcript *Transcript, options censor.Options) error {
	_, err := alignCues(ctx, aligner, transcript, options, false)
	return err
}

// Only a leased repair job can checkpoint verified cues while reporting other
// gaps. Preview and export callers require the entire requested set.
func alignCues(ctx context.Context, aligner Aligner, transcript *Transcript, options censor.Options, checkpoint bool) (int, error) {
	if transcript == nil {
		return 0, errors.New("censor alignment: missing transcript")
	}
	if transcript.pathEmpty() {
		return 0, fmt.Errorf("censor alignment: source video %s has no media path or transcript language", transcript.VideoID)
	}
	transcript.Aligned = nil
	started := time.Now()
	// Decode the full transcript once. Each worker owns one raw cue, and
	// reads neighboring context from the immutable original transcript.
	var raw []json.RawMessage
	if err := json.Unmarshal(transcript.BaseRaw, &raw); err != nil {
		return 0, err
	}
	if len(raw) != len(transcript.Cues) {
		return 0, errors.New("censor alignment: transcript cue count changed")
	}
	indexes := make([]int, 0, len(transcript.Align))
	for index := range transcript.Align {
		if index < 0 || index >= len(raw) {
			return 0, fmt.Errorf("censor alignment: cue index %d outside %d cues", index, len(raw))
		}
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	var rolling map[int]json.RawMessage
	if checkpoint {
		rolling = transcript.recoverRolling(raw, options)
	}
	failures := make([]error, len(indexes))
	group, alignCtx := errgroup.WithContext(ctx)
	// Overlap source extraction with serialized model inference.
	group.SetLimit(2)
	for position, index := range indexes {
		if alignCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			if restored := rolling[index]; restored != nil {
				raw[index] = restored
				return nil
			}
			cue := transcript.Cues[index]
			if checkpoint && transcript.displayEcho(index) {
				// A display echo is too short to measure speech. Never force
				// an entire line of words into a few milliseconds.
				failures[position] = fmt.Errorf("%w: no matching source for caption echo at %.3f", ErrUnconfirmedWord, cue.Start)
				return nil
			}
			timing, err := timeCue(alignCtx, aligner, transcript, index, options)
			if err == nil && !timing.skip {
				var updated json.RawMessage
				updated, err = applyCueTiming(raw[index], timing, transcript, options)
				if err == nil {
					raw[index] = updated
				}
			}
			// The model may accept the entire sentence but publication may
			// reject an unrelated token beyond a stale caption boundary.
			if m, ok := aligner.(Measurer); ok && (errors.Is(err, ErrUnconfirmedWord) || isContextRetryableErr(err)) {
				patch, retryErr := measureOmissions(alignCtx, m, transcript, index, options)
				if retryErr != nil {
					return retryErr
				}
				if patch != nil {
					updated, applyErr := applyCueTiming(raw[index], cueTiming{words: patch, checked: timing.checked}, transcript, options)
					if applyErr == nil {
						raw[index], err = updated, nil
					} else if !errors.Is(applyErr, ErrUnconfirmedWord) {
						return applyErr
					}
				}
			}
			if err == nil {
				return nil
			}
			// Abort on service, transport and cancellation errors. A bad
			// occurrence on its own must not discard unrelated good cues.
			err = fmt.Errorf("video %s cue %d: %w", transcript.VideoID, index, err)
			if checkpoint && (errors.Is(err, ErrUnconfirmedWord) || isContextRetryableErr(err)) {
				failures[position] = err
				return nil
			}
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var first error
	count := len(indexes)
	for _, err := range failures {
		if err != nil {
			count--
			if first == nil {
				first = err
			}
		}
	}
	if count > 0 || first == nil {
		updated, err := json.Marshal(raw)
		if err != nil {
			return 0, err
		}
		transcript.Aligned = updated
	}
	if first != nil {
		return count, fmt.Errorf("%d of %d cues unresolved: %w", len(indexes)-count, len(indexes), first)
	}
	slog.Info("source censor alignment complete", "video_id", transcript.VideoID, "cues", count, "seconds", time.Since(started).Seconds())
	return count, nil
}

func timeCue(alignCtx context.Context, aligner Aligner, transcript *Transcript, index int, options censor.Options) (cueTiming, error) {
	cue := transcript.Cues[index]
	// Keep plausible stored word times. Repair missing or implausible intervals.
	if !censor.CueNeedsAlignment(cue, options) {
		return cueTiming{skip: true}, nil
	}
	var checked map[int]alignment.Word
	long := censor.LongCensorWords(cue, options)
	measurer, canMeasure := aligner.(Measurer)
	// A gap elsewhere in a cue never authorizes rewriting an otherwise
	// valid long word. Keep its original boundaries and provenance.
	long = slices.DeleteFunc(long, func(i int) bool {
		return censor.WordValid(cue.Words[i], cue.Start, cue.End)
	})
	if canMeasure && len(long) > 0 {
		patches, err := measureLongWords(alignCtx, measurer, transcript.Path, transcript.Lang, cue, long, neighborsFor(transcript.Cues, index))
		if err != nil {
			return cueTiming{}, err
		}
		measured := applyMeasurements(cue, patches, long)
		cue.Words = append([]censor.RichWord(nil), cue.Words...)
		checked = make(map[int]alignment.Word, len(long))
		for _, i := range long {
			if !measured.Words[i].SourceMeasured {
				continue
			}
			cue.Words[i] = measured.Words[i]
			p := patches[i]
			p.SourceMeasured = true
			checked[i] = p
		}
		if !censor.CueNeedsAlignment(cue, options) {
			return cueTiming{patches: checked}, nil
		}
	}
	timing, err := alignSingleCue(alignCtx, aligner, transcript, index, cue, options)
	if err != nil {
		return cueTiming{}, err
	}
	timing.checked = checked
	return timing, nil
}

func applyCueTiming(raw json.RawMessage, timing cueTiming, t *Transcript, options censor.Options) (json.RawMessage, error) {
	var err error
	if len(timing.checked) > 0 {
		raw, err = PatchCueWordSpans(raw, timing.checked)
		if err != nil {
			return nil, err
		}
	}
	if timing.patches != nil {
		raw, err = PatchCueWordSpans(raw, timing.patches)
	} else {
		raw, err = replaceCueWords(raw, timing.words)
	}
	if err != nil {
		return nil, err
	}
	var cue censor.RichCue
	if err := json.Unmarshal(raw, &cue); err != nil {
		return nil, err
	}
	for _, hit := range censor.WordHits([]censor.RichCue{cue}, options) {
		if !hit.Aligned {
			return nil, fmt.Errorf("%w: cue %.3f-%.3f still has untimed flagged word %q", ErrUnconfirmedWord, cue.Start, cue.End, hit.Word)
		}
	}
	if !cueHasValidWord(cue) {
		return nil, fmt.Errorf("%w: cue has no usable word times", ErrUnconfirmedWord)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	fields["censor_alignment"], _ = json.Marshal(CueEvidence(fields, t.Path, t.Lang, t.MediaStamp))
	return json.Marshal(fields)
}

// cueTiming is the word update for one aligned cue. words replaces the cue.
// patches writes only those stored-word indexes and leaves the cue bounds.
type cueTiming struct {
	words   []alignment.Word
	patches map[int]alignment.Word
	checked map[int]alignment.Word
	skip    bool
}

func alignSingleCue(ctx context.Context, aligner Aligner, transcript *Transcript, index int, cue censor.RichCue, options censor.Options) (cueTiming, error) {
	attempt := func(contextText string, contextStart, contextEnd float64, prefix, count int, allowPartial bool) (cueTiming, error) {
		if contextStart == cue.Start && contextEnd == cue.End {
			contextStart, contextEnd = tightenAlignmentWindow(cue, contextStart, contextEnd)
		}
		alignmentText, surfaces := prepareCensorAlignmentText(contextText, options)
		req := alignment.Request{
			AudioPath: transcript.Path,
			Text:      alignmentText, Language: transcript.Lang,
			StartUS: int64(math.Round(contextStart * 1e6)), EndUS: int64(math.Round(contextEnd * 1e6)),
		}
		var (
			result alignment.Result
			err    error
		)
		if allowPartial {
			pa, ok := aligner.(partialAligner)
			if !ok {
				return cueTiming{}, fmt.Errorf("censor alignment: video %s cue %.3f-%.3f: partial alignment unsupported", transcript.VideoID, cue.Start, cue.End)
			}
			result, err = pa.AlignPartial(ctx, req)
		} else {
			result, err = aligner.Align(ctx, req)
		}
		words, outside, err := alignmentWords(result, err)
		if err != nil && outside == nil {
			return cueTiming{}, fmt.Errorf("censor alignment: video %s cue %.3f-%.3f: %w", transcript.VideoID, cue.Start, cue.End, err)
		}
		for _, surface := range surfaces {
			if surface.tokenIndex < 0 || surface.tokenIndex >= len(words) {
				return cueTiming{}, fmt.Errorf("censor alignment: video %s cue %.3f-%.3f returned no word for masked token %q", transcript.VideoID, cue.Start, cue.End, surface.text)
			}
			words[surface.tokenIndex].Text = surface.text
		}
		if prefix+count > len(words) {
			return cueTiming{}, fmt.Errorf("censor alignment: missing context tokens for cue %d", index)
		}
		slice := append([]alignment.Word(nil), words[prefix:prefix+count]...)
		partial := outside != nil
		sliceOutside := make([]bool, len(slice))
		if partial {
			if prefix+count > len(outside) {
				return cueTiming{}, fmt.Errorf("censor alignment: video %s cue %.3f-%.3f: %w", transcript.VideoID, cue.Start, cue.End, err)
			}
			sliceOutside = outside[prefix : prefix+count]
		}
		if allowPartial {
			for i := range slice {
				if slice[i].Untimed {
					sliceOutside[i] = true
				}
			}
		}
		// A cue that already has a real word time only receives flagged
		// repairs. Replacing the whole cue moves those times and widens
		// the cue onto the next phrase.
		if cueHasValidWord(cue) {
			patches := salvageFlaggedPatches(cue, slice, sliceOutside, options)
			if flaggedPatchesReady(cue, patches, options) {
				return cueTiming{patches: patches}, nil
			}
			if !partial {
				return cueTiming{words: slice}, nil
			}
			return cueTiming{}, fmt.Errorf("censor alignment: video %s cue %.3f-%.3f: %w", transcript.VideoID, cue.Start, cue.End, err)
		}
		if partial {
			return cueTiming{}, fmt.Errorf("censor alignment: video %s cue %.3f-%.3f: %w", transcript.VideoID, cue.Start, cue.End, err)
		}
		return cueTiming{words: slice}, nil
	}

	contextText, contextStart, contextEnd, prefix, count := CueContext(transcript.Cues, index, options)
	timing, err := attempt(contextText, contextStart, contextEnd, prefix, count, false)
	if err == nil {
		return timing, nil
	}
	expText, expStart, expEnd, expPrefix, expCount, expanded := cueExpandedContext(transcript.Cues, index, options)
	if expanded && isContextRetryableErr(err) {
		if retryTiming, retryErr := attempt(expText, expStart, expEnd, expPrefix, expCount, false); retryErr == nil {
			return retryTiming, nil
		}
	}
	if _, ok := aligner.(partialAligner); ok && isContextRetryableErr(err) {
		if expanded {
			if partialTiming, pErr := attempt(expText, expStart, expEnd, expPrefix, expCount, true); pErr == nil {
				return partialTiming, nil
			}
		}
		if partialTiming, pErr := attempt(contextText, contextStart, contextEnd, prefix, count, true); pErr == nil {
			return partialTiming, nil
		}
	}
	return cueTiming{}, err
}

func isContextRetryableErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "outside the cue") || strings.Contains(msg, "partial_unalignable")
}

// alignmentWords returns the token list from a successful align, or from a
// cue-window rejection that still named every token. Any other error returns
// no tokens.
func alignmentWords(result alignment.Result, err error) ([]alignment.Word, []bool, error) {
	if err == nil {
		return append([]alignment.Word(nil), result.Words...), nil, nil
	}
	var window *alignment.CueWindowError
	if errors.As(err, &window) && window != nil && len(window.Words) > 0 && len(window.Words) == len(window.Outside) {
		return append([]alignment.Word(nil), window.Words...), append([]bool(nil), window.Outside...), err
	}
	return nil, nil, err
}

// tightenAlignmentWindow drops leading silence from a cue that already has
// a valid word time. The lookback is one maximum word length. A cue with no
// valid word is left unchanged.
func tightenAlignmentWindow(cue censor.RichCue, start, end float64) (float64, float64) {
	var first float64
	has := false
	for _, word := range cue.Words {
		if !censor.WordValid(word, cue.Start, cue.End) {
			continue
		}
		if !has || *word.Start < first {
			first = *word.Start
			has = true
		}
	}
	if !has {
		return start, end
	}
	tightened := first - censor.WordMaxDur
	if tightened <= start || tightened >= end {
		return start, end
	}
	return tightened, end
}

func cueHasValidWord(cue censor.RichCue) bool {
	for _, word := range cue.Words {
		if censor.WordValid(word, cue.Start, cue.End) {
			return true
		}
	}
	return false
}

// salvageFlaggedPatches keeps a short placement for a flagged word that has
// no valid stored time. The placement has to overlap that stored span, sit
// inside the cue window, and stay under WordMaxDur. A stored valid time is
// left alone. A placement on the previous sentence does not overlap the
// smear and is left alone.
func salvageFlaggedPatches(cue censor.RichCue, placed []alignment.Word, outside []bool, options censor.Options) map[int]alignment.Word {
	if len(cue.Words) != len(placed) || len(outside) != len(placed) {
		return nil
	}
	patches := map[int]alignment.Word{}
	for i, stored := range cue.Words {
		if censor.WordValid(stored, cue.Start, cue.End) || outside[i] || !shortPlacement(placed[i]) || !overlapsStored(stored, placed[i]) {
			continue
		}
		text := strings.TrimSpace(stored.Text)
		if text == "" {
			text = strings.TrimSpace(stored.Word)
		}
		if wordKey(text) != wordKey(placed[i].Text) || !tokenFlagged(text, options) {
			continue
		}
		word := placed[i]
		if !fitsWordOrder(cue, i, float64(word.StartUS)/1e6, float64(word.EndUS)/1e6) {
			continue
		}
		word.Text = text
		patches[i] = word
	}
	if len(patches) == 0 {
		return nil
	}
	return patches
}

func overlapsStored(stored censor.RichWord, placed alignment.Word) bool {
	if stored.Start == nil || stored.End == nil || !(*stored.End > *stored.Start) {
		return false
	}
	start, end := float64(placed.StartUS)/1e6, float64(placed.EndUS)/1e6
	return end > *stored.Start && start < *stored.End
}

func shortPlacement(word alignment.Word) bool {
	if word.EndUS <= word.StartUS || word.StartUS < 0 {
		return false
	}
	return float64(word.EndUS-word.StartUS) <= censor.WordMaxDur*1e6
}

func tokenFlagged(text string, options censor.Options) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	hits := censor.WordHits([]censor.RichCue{{
		Start: 0, End: 1, Text: text,
		Words: []censor.RichWord{{Text: text}},
	}}, options)
	return len(hits) > 0
}

// flaggedPatchesReady reports that applying patches leaves every flagged
// token in the cue with a valid word time.
func flaggedPatchesReady(cue censor.RichCue, patches map[int]alignment.Word, options censor.Options) bool {
	if len(patches) == 0 {
		return false
	}
	words := append([]censor.RichWord(nil), cue.Words...)
	for index, word := range patches {
		if index < 0 || index >= len(words) {
			return false
		}
		start, end := float64(word.StartUS)/1e6, float64(word.EndUS)/1e6
		words[index].Start = &start
		words[index].End = &end
	}
	seen := false
	for _, hit := range censor.WordHits([]censor.RichCue{{
		Start: cue.Start, End: cue.End, Text: cue.Text, Words: words,
	}}, options) {
		seen = true
		if !hit.Aligned {
			return false
		}
	}
	return seen
}

// PatchCueWordSpans requires every requested placement to survive the merge.
// A gap repair must never report success for a discarded placement.
func PatchCueWordSpans(raw json.RawMessage, spans map[int]alignment.Word) (json.RawMessage, error) {
	updated, n, err := PatchCompatibleWordSpans(raw, spans)
	if err != nil {
		return nil, err
	}
	if n != len(spans) {
		return nil, fmt.Errorf("%w: timing conflicts with stored word order, cue bounds or source measurements", ErrUnconfirmedWord)
	}
	return updated, nil
}

// PatchCompatibleWordSpans keeps the safe subset of a partial timing repair.
// Compare each change against the merged cue, so a group may shift together.
// Reverting one proposal can expose another conflict with the restored time.
// Drop conflicts simultaneously on each pass so map order cannot choose a winner.
func PatchCompatibleWordSpans(raw json.RawMessage, spans map[int]alignment.Word) (json.RawMessage, int, error) {
	var original censor.RichCue
	if err := json.Unmarshal(raw, &original); err != nil {
		return nil, 0, err
	}
	merged := original
	merged.Words = slices.Clone(original.Words)
	keep := make(map[int]alignment.Word, len(spans))
	for i, span := range spans {
		if i < 0 || i >= len(original.Words) {
			return nil, 0, fmt.Errorf("word index %d outside %d words", i, len(original.Words))
		}
		w := original.Words[i]
		if span.Untimed || w.SourceMeasured && censor.WordValid(w, original.Start, original.End) {
			continue
		}
		start, end := float64(span.StartUS)/1e6, float64(span.EndUS)/1e6
		w.Start, w.End, w.SourceMeasured = &start, &end, span.SourceMeasured
		if censor.WordValid(w, original.Start, original.End) {
			merged.Words[i] = w
			keep[i] = span
		}
	}
	for len(keep) > 0 {
		var conflicts []int
		for i := range keep {
			w := merged.Words[i]
			if !fitsWordOrder(merged, i, *w.Start, *w.End) {
				conflicts = append(conflicts, i)
			}
		}
		if len(conflicts) == 0 {
			break
		}
		for _, i := range conflicts {
			merged.Words[i] = original.Words[i]
			delete(keep, i)
		}
	}
	if len(keep) == 0 {
		return raw, 0, nil
	}
	var cue map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cue); err != nil {
		return nil, 0, err
	}
	var words []json.RawMessage
	if err := json.Unmarshal(cue["words"], &words); err != nil {
		return nil, 0, err
	}
	for index, span := range keep {
		encoded, err := withWordTiming(words[index], span)
		if err != nil {
			return nil, 0, err
		}
		words[index] = encoded
	}
	encodedWords, err := json.Marshal(words)
	if err != nil {
		return nil, 0, err
	}
	cue["words"] = encodedWords
	updated, err := json.Marshal(cue)
	return updated, len(keep), err
}

// Preserve the exact stored surface, alternate keys, speaker IDs and
// annotations. Decoding metadata through float64 would round large integers.
func withWordTiming(raw json.RawMessage, span alignment.Word) (json.RawMessage, error) {
	if span.Untimed || span.StartUS < 0 || span.EndUS <= span.StartUS {
		return nil, fmt.Errorf("%w: invalid aligned word span for %q", ErrUnconfirmedWord, span.Text)
	}
	var obj map[string]json.RawMessage
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, err
		}
	}
	if obj == nil {
		obj = make(map[string]json.RawMessage)
		obj["text"], _ = json.Marshal(span.Text)
	}
	obj["start"], _ = json.Marshal(float64(span.StartUS) / 1e6)
	obj["end"], _ = json.Marshal(float64(span.EndUS) / 1e6)
	if span.SourceMeasured {
		obj["source_measured"] = json.RawMessage("true")
	} else {
		delete(obj, "source_measured")
	}
	if span.Score != nil {
		score, err := json.Marshal(*span.Score)
		if err != nil {
			return nil, err
		}
		obj["score"] = score
	}
	return json.Marshal(obj)
}

func (t *Transcript) pathEmpty() bool {
	return t == nil || t.Path == "" || t.Lang == ""
}

// prepareCensorAlignmentText makes only catalogued, obfuscated blocked tokens
// readable to the aligner, then records where to restore the original surface
// form on its returned, real word timing. All other cue text is left intact.
func prepareCensorAlignmentText(text string, options censor.Options) (string, []alignmentSurface) {
	matches := maskedSurfacePattern.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text, nil
	}
	var out strings.Builder
	out.Grow(len(text))
	cursor, tokenIndex := 0, 0
	var surfaces []alignmentSurface
	for _, match := range matches {
		before := text[cursor:match[0]]
		out.WriteString(before)
		tokenIndex += alignment.TokenCount(before)
		surface := text[match[0]:match[1]]
		canonical, ok := censor.CanonicalAlignmentToken(surface, options)
		if !ok {
			out.WriteString(surface)
			tokenIndex += alignment.TokenCount(surface)
		} else {
			out.WriteString(canonical)
			surfaces = append(surfaces, alignmentSurface{tokenIndex: tokenIndex, text: surface})
			tokenIndex += alignment.TokenCount(canonical)
		}
		cursor = match[1]
	}
	tail := text[cursor:]
	out.WriteString(tail)
	return out.String(), surfaces
}

// ReplaceCueWords updates word timing without changing saved cue boundaries.
// Neighboring audio helps recognition, but it must not move the caption.
func ReplaceCueWords(raw []byte, cueIndex int, words []alignment.Word) ([]byte, error) {
	var cues []json.RawMessage
	if err := json.Unmarshal(raw, &cues); err != nil {
		return nil, err
	}
	if cueIndex < 0 || cueIndex >= len(cues) {
		return nil, fmt.Errorf("cue index %d outside %d cues", cueIndex, len(cues))
	}
	updated, err := replaceCueWords(cues[cueIndex], words)
	if err != nil {
		return nil, err
	}
	cues[cueIndex] = updated
	return json.Marshal(cues)
}

func replaceCueWords(raw json.RawMessage, words []alignment.Word) (json.RawMessage, error) {
	var cue map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cue); err != nil {
		return nil, err
	}
	// Keep the original JSON and exact Whisper boundaries for unambiguously
	// matched words when inserting a missing occurrence into a partially timed cue.
	var original censor.RichCue
	if err := json.Unmarshal(raw, &original); err != nil {
		return nil, err
	}
	surfaces := make([]string, len(words))
	for i, w := range words {
		surfaces[i] = w.Text
	}
	indexes, matched := storedWordIndexes(original.Words, surfaces)
	if !matched || len(indexes) != len(original.Words) {
		return nil, fmt.Errorf("%w: aligned tokens do not match stored cue words", ErrUnconfirmedWord)
	}
	var originalWords []json.RawMessage
	if rawWords := cue["words"]; len(rawWords) > 0 {
		if err := json.Unmarshal(rawWords, &originalWords); err != nil {
			return nil, err
		}
	}
	anchors := original
	anchors.Words = make([]censor.RichWord, len(words))
	for i, j := range indexes {
		anchors.Words[i] = original.Words[j]
	}
	encodedWords := make([]json.RawMessage, 0, len(words))
	timed := false
	for i, word := range words {
		var stored json.RawMessage
		j, found := indexes[i]
		if found && censor.WordValid(original.Words[j], original.Start, original.End) {
			stored = originalWords[j]
		}
		if word.Untimed && stored == nil {
			// Incomplete alignment cannot silently delete a stored token.
			if found {
				encodedWords = append(encodedWords, originalWords[j])
			}
			continue
		}
		start, end := float64(word.StartUS)/1e6, float64(word.EndUS)/1e6
		if stored != nil {
			start, end = *original.Words[j].Start, *original.Words[j].End
		}
		if !finiteAlignmentTime(start) || !finiteAlignmentTime(end) || end <= start {
			return nil, fmt.Errorf("invalid aligned word span for %q", word.Text)
		}
		if stored == nil {
			if !fitsWordOrder(anchors, i, start, end) {
				return nil, fmt.Errorf("%w: timing for %q conflicts with the stored word order", ErrUnconfirmedWord, word.Text)
			}
			placed := censor.RichWord{Text: word.Text, Start: &start, End: &end, SourceMeasured: word.SourceMeasured}
			if !censor.WordValid(placed, original.Start, original.End) {
				return nil, fmt.Errorf("%w: placement outside stored cue or unusable word span", ErrUnconfirmedWord)
			}
			anchors.Words[i] = placed
		}
		timed = true
		if stored == nil {
			if found {
				stored = originalWords[j]
			}
			var err error
			stored, err = withWordTiming(stored, word)
			if err != nil {
				return nil, err
			}
		}
		encodedWords = append(encodedWords, stored)
	}
	if !timed {
		return nil, fmt.Errorf("%w: alignment returned no timed words", ErrUnconfirmedWord)
	}
	wordJSON, err := json.Marshal(encodedWords)
	if err != nil {
		return nil, err
	}
	cue["words"] = wordJSON
	return json.Marshal(cue)
}

func finiteAlignmentTime(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
