package wordalign

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// Measurements are derived media assets. The source file identity, transcript
// words and measurement version are part of the key. Source transcripts and
// project revisions are never rewritten by previewing a clip.
type SourceMeasurements struct {
	path, lang, directory string
}

func OpenMeasurements(path, lang string) *SourceMeasurements {
	return OpenMountedMeasurements(path, path, lang)
}

// OpenMountedMeasurements uses a shared recording's local stat and the media
// path visible to the alignment service. The cache identity must match on both hosts.
func OpenMountedMeasurements(local, path, lang string) *SourceMeasurements {
	info, err := os.Stat(local)
	if err != nil || !info.Mode().IsRegular() || lang == "" {
		return nil
	}
	root := os.Getenv("EXPORTS_DIR")
	if root == "" {
		root = "/exports"
	}
	source := sha256.Sum256([]byte(fmt.Sprintf("two-window-v5|%s|%d|%d|%s", path, info.Size(), info.ModTime().UnixNano(), lang)))
	return &SourceMeasurements{path: path, lang: lang, directory: filepath.Join(root, ".word-times", fmt.Sprintf("%x", source))}
}

type measureTask struct {
	source    *SourceMeasurements
	key       string
	cue       censor.RichCue
	long      []int
	recheck   []int
	neighbors cueNeighbors
	queueKey  string
}

type backgroundMeasurementKey struct{}
type exportMeasurementKey struct{}
type queuedExportMeasurementKey struct{}

// QueuedExportMeasurements checks frozen cuts before speculative library
// warming. Use background inference so a live render keeps playback priority.
func QueuedExportMeasurements(ctx context.Context) context.Context {
	return context.WithValue(ctx, queuedExportMeasurementKey{}, true)
}

// Stopped exports have already been requested. Check their missing evidence
// after editor requests but before speculative library warming.
func ExportMeasurements(ctx context.Context) context.Context {
	return context.WithValue(ctx, exportMeasurementKey{}, true)
}

func BackgroundMeasurements(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundMeasurementKey{}, true)
}

var measurementQueue = make(chan measureTask, 512)
var interactiveMeasurements = make(chan measureTask, 256)
var exportMeasurements = make(chan measureTask, 96)
var queuedExportMeasurements = make(chan measureTask, 256)
var queuedMeasurements sync.Map

// The queue warmer leaves capacity for projects opened in the editor.
func MeasurementQueueBusy() bool { return len(measurementQueue) >= cap(measurementQueue)/2 }

var startMeasurementWorker sync.Once

// While the sidecar separates overlapping voices it can still serve a
// second alignment. Serialize requests for the same cache key separately.
var measurementSlot = make(chan struct{}, 2)
var measuring sync.Map

const recoverySuffix = ".phrase-v10"

func (t measureTask) phraseSuffix() string {
	for _, i := range t.recheck {
		if a, b := t.stemAnchors(i); a != "" || b != "" {
			return ".phrase-v11-stems"
		}
	}
	for _, i := range t.recheck {
		if t.overlappingTurn(i) {
			return ".phrase-v10-dialogue"
		}
	}
	return recoverySuffix
}

func (t measureTask) read() (map[int]alignment.Word, bool) {
	// Keep successful older placements, including in partially resolved cues.
	// Retry only unresolved words once with the new recognizer.
	patches, ok := t.readFile()
	if !ok || len(t.unresolved(patches)) == 0 {
		return patches, ok
	}
	file := t
	file.key += t.phraseSuffix()
	if latest, ok := file.readFile(); ok {
		return latest, true
	}
	versions := []string{".phrase-v9", ".phrase-v8", ".phrase-v7", ".phrase-v6", ".phrase-v5", ".phrase-v4", ".phrase-v3", ".phrase-v2", ".phrase-v1"}
	if t.phraseSuffix() == ".phrase-v11-stems" {
		versions = append([]string{".phrase-v10-dialogue", recoverySuffix}, versions...)
	}
	for _, suffix := range versions {
		file.key = t.key + suffix
		if old, ok := file.readFile(); ok {
			return old, len(t.unresolved(old)) == 0
		}
	}
	return patches, false
}

func (t measureTask) readFile() (map[int]alignment.Word, bool) {
	raw, err := os.ReadFile(t.key)
	if err != nil {
		return nil, false
	}
	var patches map[int]alignment.Word
	if json.Unmarshal(raw, &patches) != nil || patches == nil {
		return nil, false
	}
	return patches, true
}

func (t measureTask) measure(ctx context.Context) (map[int]alignment.Word, error) {
	done := make(chan struct{})
	for {
		active, busy := measuring.LoadOrStore(t.key, done)
		if !busy {
			break
		}
		select {
		case <-active.(chan struct{}):
			if patches, ready := t.read(); ready {
				return patches, nil
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer func(key string) {
		measuring.Delete(key)
		close(done)
	}(t.key)
	select {
	case measurementSlot <- struct{}{}:
		defer func() { <-measurementSlot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	patches, ready := t.read()
	if ready {
		return patches, nil
	}
	cached := patches != nil
	// Empty keys are synchronous exports. The background queue warmer
	// uses the bare file key and must yield to interactive work.
	if t.queueKey == "" || strings.HasPrefix(t.queueKey, "open:") || strings.HasPrefix(t.queueKey, "export:") {
		ctx = alignment.WithPlaybackPriority(ctx)
	}
	var err error
	client := alignment.FromEnv()
	if !cached && (len(t.recheck) > 0 || len(t.long) > 0) {
		patches, err = measureTargets(ctx, client, t.source.path, t.source.lang, t.cue, t.long, t.recheck, t.neighbors)
	} else if !cached {
		patches, err = MeasureWords(ctx, client, t.source.path, t.source.lang, t.cue)
	}
	if err != nil {
		return nil, err
	}
	if missing := t.unresolved(patches); len(missing) > 0 {
		if !cached {
			if _, err := t.save(patches); err != nil {
				return nil, err
			}
		}
		v4 := t
		v4.key += ".phrase-v4"
		_, tried := v4.readFile()
		v5 := t
		v5.key += ".phrase-v5"
		_, ordered := v5.readFile()
		v6 := t
		v6.key += ".phrase-v6"
		_, upgrade := v6.readFile()
		v7 := t
		v7.key += ".phrase-v7"
		_, shortRead := v7.readFile()
		v8, v9 := t, t
		v8.key += ".phrase-v8"
		v9.key += ".phrase-v9"
		_, paired := v8.readFile()
		_, dialogue := v9.readFile()
		shortRead = shortRead || paired || dialogue
		ordered = ordered || upgrade || shortRead
		tried = tried || ordered
		if !tried {
			if err := t.recoverPhrase(ctx, client, patches, missing); err != nil {
				return nil, err
			}
		}
		if !ordered {
			if err := t.recoverOrder(ctx, client, patches); err != nil {
				return nil, err
			}
		}
		if !tried {
			if err := t.recoverSpeech(ctx, client, patches); err != nil {
				// An optional verifier being offline must not discard usable
				// measurements or cache a temporary outage as a disagreement.
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				slog.Warn("optional source speech verification unavailable", "error", err)
				return patches, nil
			}
		}
		if !shortRead {
			err = t.speechPass(ctx, client, patches, true, upgrade)
		}
		if err == nil && !dialogue && (!paired || t.phraseSuffix() != recoverySuffix) {
			err = t.recoverPairedWord(ctx, client, patches)
		}
		if err == nil && len(t.unresolved(patches)) > 0 {
			err = t.recoverAnchoredRepeats(ctx, client, patches)
		}
		if err == nil && len(t.unresolved(patches)) > 0 {
			err = t.recoverEdgeWords(ctx, client, patches)
		}
		if err == nil && len(t.unresolved(patches)) > 0 {
			err = t.recoverEdgeStems(ctx, client, patches)
		}
		if err == nil && len(t.unresolved(patches)) > 0 {
			err = t.recoverBoundaryPhrase(ctx, client, patches)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			slog.WarnContext(ctx, "short speech verification unavailable", "error", err)
			return patches, nil
		}
		t.key += t.phraseSuffix()
	}
	return t.save(patches)
}

func (t measureTask) save(patches map[int]alignment.Word) (map[int]alignment.Word, error) {
	if err := os.MkdirAll(t.source.directory, 0755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(t.source.directory, ".measuring-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(patches)
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if err = os.Rename(f.Name(), t.key); err != nil {
		return nil, err
	}
	return patches, nil
}

func nextMeasurement(editor, stopped, queued, library <-chan measureTask) measureTask {
	for _, queue := range []<-chan measureTask{editor, stopped, queued} {
		select {
		case task := <-queue:
			return task
		default:
		}
	}
	select {
	case task := <-editor:
		return task
	case task := <-stopped:
		return task
	case task := <-queued:
		return task
	case task := <-library:
		return task
	}
}

func runMeasurements() {
	for {
		task := nextMeasurement(interactiveMeasurements, exportMeasurements, queuedExportMeasurements, measurementQueue)
		// Recovery may be waiting behind a speaker separation. Give those
		// tasks enough time to save a receipt instead of repeating inference.
		timeout := 90 * time.Second
		if len(task.recheck) > 0 {
			timeout = 4 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		_, err := task.measure(ctx)
		cancel()
		if err != nil {
			slog.Warn("measure review word times", "error", err)
		}
		queuedMeasurements.Delete(task.queueKey)
	}
}

func wordKey(s string) string {
	return strings.ToLower(strings.TrimFunc(strings.TrimSpace(s), unicode.IsPunct))
}

// IncludeOmittedWords recovers omitted tokens from cue text when the stored words
// are a subsequence. Repeated tokens with missing occurrences need fresh timing
// for that token because the stored index cannot identify which occurrence it was.
func IncludeOmittedWords(cue censor.RichCue) censor.RichCue {
	fields := strings.Fields(cue.Text)
	if len(cue.Words) == 0 || len(fields) <= len(cue.Words) {
		return cue
	}

	matched, ok := storedWordIndexes(cue.Words, fields)
	if !ok {
		return cue
	}
	rebuilt := make([]censor.RichWord, len(fields))
	for i, t := range fields {
		if j, ok := matched[i]; ok {
			rebuilt[i] = cue.Words[j]
		} else {
			rebuilt[i].Text = t
		}
	}
	cue.Words = rebuilt
	return cue
}

// storedWordIndexes maps the transcript's ordered tokens to matching surfaces.
// A missing occurrence of a repeated word makes that word's indexes ambiguous.
func storedWordIndexes(stored []censor.RichWord, fields []string) (map[int]int, bool) {
	counts := make(map[string]int)
	for _, t := range fields {
		counts[wordKey(t)]++
	}
	for _, w := range stored {
		counts[wordKey(w.Text)]--
	}
	j := 0
	matches := make(map[int]int, len(stored))
	for i, t := range fields {
		if j < len(stored) && wordKey(stored[j].Text) == wordKey(t) {
			if counts[wordKey(t)] == 0 {
				matches[i] = j
			}
			j++
		}
	}
	return matches, j == len(stored)
}

// fitsWordOrder checks a proposed gap repair against existing timed words.
// Whisper can emit overlapping intervals, so only a reversed word order
// (an entire interval on the wrong side of an anchor) rules out a placement.
func fitsWordOrder(cue censor.RichCue, index int, start, end float64) bool {
	for i, other := range cue.Words {
		if i == index || !censor.WordValid(other, cue.Start, cue.End) {
			continue
		}
		if i < index && end <= *other.Start || i > index && start >= *other.End {
			return false
		}
	}
	return true
}

func (s *SourceMeasurements) playbackTask(cues []censor.RichCue, index int, cue censor.RichCue, long, recheck []int) measureTask {
	t := measureTask{source: s, cue: cue, long: long, recheck: recheck}
	if len(long) > 0 || len(recheck) > 0 {
		t.neighbors = neighborsFor(cues, index)
	}
	t.setKey()
	return t
}

func (t *measureTask) setKey() {
	raw, _ := json.Marshal([]any{t.cue, t.long, t.neighbors, t.recheck})
	if left, right := t.singleWordContext(); left != "" || right != "" {
		raw = append(raw, "adjacent-speech-v1"...)
	}
	t.key = filepath.Join(t.source.directory, fmt.Sprintf("%x.json", sha256.Sum256(raw)))
}

// A mask such as f**king splits into two aligner tokens. Use the same
// catalogued spellings as gap repair for both recognition and corroboration.
// Keep one slot per stored word, including repeated and ambiguous occurrences.
func (t *measureTask) preparePlaybackText(opt censor.Options) {
	if !opt.Enabled || len(t.recheck)+len(t.long) == 0 {
		return
	}
	changed := false
	for _, c := range []*censor.RichCue{&t.cue, t.neighbors.Before, t.neighbors.After} {
		if c == nil {
			continue
		}
		if text, _ := prepareCensorAlignmentText(c.Text, opt); text != c.Text {
			c.Text = text
			changed = true
		}
	}
	cloned := false
	for i, w := range t.cue.Words {
		text, _ := prepareCensorAlignmentText(w.Text, opt)
		if text == w.Text || alignment.TokenCount(text) != 1 {
			continue
		}
		if !cloned {
			t.cue.Words = slices.Clone(t.cue.Words)
			cloned = true
		}
		t.cue.Words[i].Text, t.cue.Words[i].Word = text, text
	}
	if changed || cloned {
		// Previously cached disagreements used the split spelling.
		t.setKey()
	}
}

// PrimePlayback validates two previously measured audio windows for a fully
// timed cue. Never cache a partial match or replace a live measurement.
func (s *SourceMeasurements) PrimePlayback(ctx context.Context, cues []censor.RichCue, index int, opt censor.Options, client Measurer) (string, error) {
	if s == nil || index < 0 || index >= len(cues) || client == nil {
		return "", fmt.Errorf("missing recording, cue or measurements")
	}
	cue := cues[index]
	if censor.CueNeedsAlignment(cue, opt) {
		return "gap", nil
	}
	for _, w := range cue.Words {
		if !censor.WordValid(w, cue.Start, cue.End) {
			return "gap", nil
		}
	}
	targets := censor.PlaybackCensorWords(cue, opt)
	if len(targets) == 0 {
		return "skip", nil
	}
	t := s.playbackTask(cues, index, cue, nil, targets)
	t.preparePlaybackText(opt)
	if _, ok := t.read(); ok {
		return "cached", nil
	}
	patches, err := measureTargets(ctx, client, s.path, s.lang, t.cue, nil, targets, cueNeighbors{})
	if err != nil {
		return "", err
	}
	got := applyPlaybackMeasurements(t.cue, patches, nil, targets)
	for _, i := range targets {
		if !got.Words[i].SourceMeasured {
			return "unconfirmed", nil
		}
	}
	if _, ok := t.read(); ok {
		return "cached", nil
	}
	_, err = t.save(patches)
	return "confirmed", err
}

// Apply overlays confirmed word times on a private copy. Interactive builds
// enqueue cold entries and return immediately. An export waits for its cut.
func (s *SourceMeasurements) Apply(ctx context.Context, cues []censor.RichCue, index int, opt censor.Options, wait bool) (censor.RichCue, bool, error) {
	return s.apply(ctx, cues, index, opt, wait, false)
}

// Cached overlays any existing evidence without queueing inference or writing
// a receipt. The boolean is false for a cold or incomplete recovery.
func (s *SourceMeasurements) Cached(cues []censor.RichCue, index int, opt censor.Options) (censor.RichCue, bool) {
	cue, pending, _ := s.apply(context.Background(), cues, index, opt, false, true)
	return cue, !pending
}

func (s *SourceMeasurements) apply(ctx context.Context, cues []censor.RichCue, index int, opt censor.Options, wait, cacheOnly bool) (censor.RichCue, bool, error) {
	cue := cues[index]
	if s == nil {
		return cue, false, nil
	}
	if opt.Enabled && censor.CueNeedsAlignment(cue, opt) {
		cue = restoreStrippedMasks(cue, opt)
		cue = IncludeOmittedWords(cue)
	}
	complete := len(cue.Words) > 0
	for _, w := range cue.Words {
		if !censor.WordValid(w, cue.Start, cue.End) {
			complete = false
			break
		}
	}
	if len(cue.Words) == 0 {
		for _, text := range strings.Fields(cue.Text) {
			cue.Words = append(cue.Words, censor.RichWord{Text: text})
		}
	}
	if len(cue.Words) == 0 {
		return cue, false, nil
	}
	long := censor.LongCensorWords(cue, opt)
	var recheck []int
	if s.path != "" {
		recheck = censor.PlaybackCensorWords(cue, opt)
	}
	if complete && len(long) == 0 && len(recheck) == 0 {
		return cue, false, nil
	}
	t := s.playbackTask(cues, index, cue, long, recheck)
	t.preparePlaybackText(opt)
	patches, ok := t.read()
	if !ok && !cacheOnly {
		if !wait {
			queue := interactiveMeasurements
			t.queueKey = "open:" + t.key
			if ctx.Value(exportMeasurementKey{}) == true {
				queue = exportMeasurements
				t.queueKey = "export:" + t.key
			} else if ctx.Value(queuedExportMeasurementKey{}) == true {
				queue = queuedExportMeasurements
				t.queueKey = "queued:" + t.key
			} else if ctx.Value(backgroundMeasurementKey{}) == true {
				queue = measurementQueue
				t.queueKey = t.key
			}
			if _, loaded := queuedMeasurements.LoadOrStore(t.queueKey, true); !loaded {
				startMeasurementWorker.Do(func() { go runMeasurements() })
				select {
				case queue <- t:
				default:
					queuedMeasurements.Delete(t.queueKey)
				}
			}
			return cue, true, nil
		}
		var err error
		patches, err = t.measure(ctx)
		if err != nil {
			return cue, false, err
		}
	}
	// Speech verification compares acoustic context with the same spellings
	// used during measurement. Only the timing overlay reaches the caller.
	measured := applyPlaybackMeasurements(t.cue, patches, long, recheck)
	measured.Text = cue.Text
	for i, w := range cue.Words {
		measured.Words[i].Text, measured.Words[i].Word = w.Text, w.Word
	}
	return measured, cacheOnly && !ok, nil
}

func applyPlaybackMeasurements(cue censor.RichCue, patches map[int]alignment.Word, long, recheck []int) censor.RichCue {
	if patches[0].CompletePhrase {
		if measured, ok := orderedChain(cue, patches, recheck); ok {
			return measured
		}
	}
	measured := applyMeasurements(cue, patches, long)
	for _, i := range recheck {
		p, ok := patches[i]
		if !ok || p.Untimed {
			continue
		}
		start, end := float64(p.StartUS)/1e6, float64(p.EndUS)/1e6
		inside := start >= cue.Start && end <= cue.End && fitsWordOrder(cue, i, start, end)
		if p.SourceMeasured {
			inside = speechFits(cue, i, p)
		}
		if inside && end > start {
			measured.Words[i].Start, measured.Words[i].End = &start, &end
			measured.Words[i].SourceMeasured = true
		}
	}
	return measured
}

func applyMeasurements(cue censor.RichCue, patches map[int]alignment.Word, long []int) censor.RichCue {
	cue.Words = slices.Clone(cue.Words)
	for i, w := range cue.Words {
		check := slices.Contains(long, i)
		if !check && censor.WordValid(w, cue.Start, cue.End) {
			continue
		}
		p, ok := patches[i]
		if ok && p.SourceMeasured {
			// Speech placements need the additional checks in speechFits.
			continue
		}
		if ok && p.Untimed && !check {
			cue.Words[i].Start, cue.Words[i].End = nil, nil
			continue
		}
		if !ok || p.Untimed || (check && !overlapsStored(w, p)) {
			continue
		}
		a, b := float64(p.StartUS)/1e6, float64(p.EndUS)/1e6
		if fitsWordOrder(cue, i, a, b) {
			cue.Words[i].Start, cue.Words[i].End = &a, &b
			cue.Words[i].SourceMeasured = true
		}
	}
	return cue
}
