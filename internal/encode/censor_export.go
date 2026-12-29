package encode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/audiobeds"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// censorJob loads each transcript once and owns temporary replacement beds.
type censorJob struct {
	q              *db.Queries
	opt            censor.Options
	cues           map[string][]storedCue
	known          map[string]bool
	titles         map[string]string
	beds           []string
	result         CensorResult
	failed         bool
	precomputeTone bool
	// Effects may require a longer read than the final output range.
	trimStart, trimDuration float64
	// seen counts words_flagged once per video, folded word, and source start.
	seen map[string]struct{}
	// media is the transcript payload and source path used to realign a cut.
	// The row itself is not written.
	media map[string]censorSource
}

// censorSource is the transcript bytes and media path for one video.
type censorSource struct {
	version string
	raw     []byte
	path    string
	lang    string
}

// storedCue is one transcript cue used while censoring.
type storedCue struct {
	censor.RichCue
}

// newCensorJob is nil when this export's render options omit a censor block
// or leave it disabled. A missing block is not filled from a project or
// runtime default, so the cut stays unfiltered.
func newCensorJob(q *db.Queries, renderJSON []byte) *censorJob {
	opt := censorFromRender(renderJSON)
	if !opt.Enabled {
		return nil
	}
	return &censorJob{
		q:      q,
		opt:    opt,
		cues:   map[string][]storedCue{},
		known:  map[string]bool{},
		titles: map[string]string{},
		seen:   map[string]struct{}{},
		result: CensorResult{
			Enabled:     true,
			Mode:        opt.Mode,
			PadMS:       opt.PadMS,
			FailedWords: []FailedWord{},
			Spans:       []CensorSpan{},
		},
	}
}

func censorFromRender(raw []byte) censor.Options {
	if len(raw) == 0 {
		return censor.Options{}
	}
	var o stitch.RenderOptions
	if err := json.Unmarshal(raw, &o); err != nil || o.Censor == nil || !o.Censor.Enabled {
		return censor.Options{}
	}
	o.Censor.Normalize()
	return *o.Censor
}

func (j *censorJob) cleanup() {
	if j == nil {
		return
	}
	for _, p := range j.beds {
		_ = os.Remove(p)
	}
}

func (j *censorJob) mask(text string) string {
	if j == nil || !j.opt.Enabled {
		return text
	}
	return censor.MaskText(text, j.opt)
}

func (j *censorJob) maskFn() func(string) string {
	if j == nil || !j.opt.Enabled {
		return nil
	}
	return func(text string) string { return censor.MaskText(text, j.opt) }
}

func (j *censorJob) load(ctx context.Context, videoID string) ([]storedCue, bool, error) {
	if cues, ok := j.cues[videoID]; ok {
		return cues, j.known[videoID], nil
	}
	var id pgtype.UUID
	if err := id.Scan(videoID); err != nil {
		return nil, false, err
	}
	var raw []byte
	var lang string
	var version string
	repaired, err := j.q.GetRepairedVideoTranscript(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, fmt.Errorf("load repaired transcript: %w", err)
	}
	if repaired != nil && len(repaired.Cues) > 0 {
		raw = repaired.Cues
		version = repaired.ID.String() + "@" + repaired.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)
		lang = language.Tag(repaired.Lang).String()
	}
	if len(raw) == 0 {
		row, err := j.q.GetVideoTranscript(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			j.cues[videoID] = nil
			j.known[videoID] = false
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("load transcript: %w", err)
		}
		if row != nil {
			raw = row.Cues
			version = row.ID.String() + "@" + row.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)
			lang = language.Tag(row.Lang).String()
		}
	}
	path := ""
	if video, vErr := j.q.GetVideoByID(ctx, id); vErr == nil && video != nil && video.VideoPath != nil {
		path = strings.TrimSpace(*video.VideoPath)
	} else if vErr != nil && !errors.Is(vErr, pgx.ErrNoRows) {
		slog.Warn("censor playback source path unavailable", "video_id", videoID, "error", vErr)
	}
	if j.media == nil {
		j.media = map[string]censorSource{}
	}
	j.media[videoID] = censorSource{raw: append([]byte(nil), raw...), path: path, lang: lang, version: version}
	rich, err := censor.LoadRich(raw)
	if err != nil {
		return nil, false, err
	}
	cues := make([]storedCue, len(rich))
	for i, cue := range rich {
		cues[i] = storedCue{RichCue: cue}
	}
	known := len(cues) > 0
	j.cues[videoID] = cues
	j.known[videoID] = known
	return cues, known, nil
}

// apply mutates a segment's audio. A stored word time is placed on that word.
// Unresolved words are collected across cuts for the export preflight.
func (j *censorJob) apply(ctx context.Context, seg *ffmpeg.Segment, videoID string, start, dur time.Duration, outputOffsets ...time.Duration) error {
	if j == nil || seg == nil || !j.opt.Enabled || videoID == "" || !seg.HasAudio || dur <= 0 {
		return nil
	}
	var outputOffset time.Duration
	if len(outputOffsets) > 0 {
		outputOffset = outputOffsets[0]
	}
	j.opt.Normalize()
	cues, _, err := j.load(ctx, videoID)
	if err != nil {
		j.failed = true
		return fmt.Errorf("censor: transcript for video %s: %w — export not rendered", videoID, err)
	}
	if !hasStoredWordTimings(cues) {
		if j.speechlessAudio(ctx, videoID) {
			return nil
		}
		if !storedCuesFlagged(cues, j.opt) {
			j.failed = true
			title, titleErr := j.videoTitle(ctx, videoID)
			if titleErr != nil {
				return fmt.Errorf("censor: video %s title lookup failed: %w", videoID, titleErr)
			}
			return missingWordTimingsError(videoID, title)
		}
	}
	if media, ok := j.media[videoID]; ok {
		if source := wordalign.OpenMeasurements(media.path, media.lang); source != nil {
			rich := make([]censor.RichCue, len(cues))
			for i, c := range cues {
				rich[i] = c.RichCue
			}
			cut := censor.Cut{SourceStart: start.Seconds(), Duration: dur.Seconds(), Speed: censorPlaybackSpeed(seg)}
			if _, err := stitch.ApplySourceTiming(ctx, nil, videoID, source, rich, j.opt, []censor.Cut{cut}, true); err != nil {
				return err
			}
			cues = make([]storedCue, len(rich))
			for i, c := range rich {
				cues[i] = storedCue{RichCue: c}
			}
		}
	}
	pass, err := segmentCensorPass(cues, j.opt, videoID, start, dur, censorPlaybackSpeed(seg))
	if err != nil {
		j.absorb(pass, false, outputOffset)
		j.failed = true
		return err
	}
	spans := append([]censor.Span(nil), pass.Spans...)
	if j.opt.Mode == "clip" && len(seg.ManualSpans) > 0 {
		spans = append(spans, seg.ManualSpans...)
	}
	if len(spans) == 0 {
		j.absorb(pass, true, outputOffset)
		return nil
	}
	audio := censor.ForAudio(spans)
	switch j.opt.Mode {
	case "pitch":
		if f := censor.PitchFilter(audio, j.opt.Pitch); f != "" {
			seg.AudioFilters = append(seg.AudioFilters, f)
		}
	case "tone":
		if j.precomputeTone {
			f, err := os.CreateTemp("", "rewind-censor-*.flac")
			if err != nil {
				return err
			}
			path := f.Name()
			if err := f.Close(); err != nil {
				os.Remove(path)
				return err
			}
			j.beds = append(j.beds, path)
			length := dur.Seconds()
			if err := censor.WriteToneControl(ctx, path, audio, length, j.opt.ToneHz); err != nil {
				return fmt.Errorf("prepare censor control: %w", err)
			}
			seg.CensorControl = path
			break
		}
		if f := censor.ToneFilter(audio, j.opt.ToneHz); f != "" {
			seg.AudioFilters = append(seg.AudioFilters, f)
		}
	case "clip":
		path, bedErr := j.writeBed(ctx, audio, dur.Seconds())
		if bedErr != nil {
			return bedErr
		}
		seg.CensorBed = path
		seg.CensorEnable = censor.SilenceFilter(audio)
	default:
		if f := censor.SilenceFilter(audio); f != "" {
			seg.AudioFilters = append(seg.AudioFilters, f)
		}
	}
	j.absorb(pass, true, outputOffset)
	return nil
}

// speechlessAudio reports a stored probe with no speech audio.
// A missing row or a missing bitrate keeps the word-timing requirement.
func (j *censorJob) speechlessAudio(ctx context.Context, videoID string) bool {
	if j == nil || j.q == nil {
		return false
	}
	var id pgtype.UUID
	if err := id.Scan(videoID); err != nil {
		return false
	}
	video, err := j.q.GetVideoByID(ctx, id)
	if err != nil || video == nil {
		return false
	}
	return video.ProbeData.Speechless()
}

func storedCuesFlagged(cues []storedCue, opt censor.Options) bool {
	rich := make([]censor.RichCue, len(cues))
	for i, cue := range cues {
		rich[i] = cue.RichCue
	}
	return len(censor.WordHits(rich, opt)) > 0
}

func hasStoredWordTimings(cues []storedCue) bool {
	for _, cue := range cues {
		for _, word := range cue.Words {
			if censor.WordValid(word, cue.Start, cue.End) {
				return true
			}
		}
	}
	return false
}

func missingWordTimingsError(videoID, title string) error {
	return fmt.Errorf("censor: video %s %q has no word timings; re-transcribe it", videoID, title)
}

func (j *censorJob) videoTitle(ctx context.Context, videoID string) (string, error) {
	if title, ok := j.titles[videoID]; ok {
		return title, nil
	}
	var id pgtype.UUID
	if err := id.Scan(videoID); err != nil {
		return "", err
	}
	if j.q == nil {
		return "", fmt.Errorf("database handle missing")
	}
	video, err := j.q.GetVideoByID(ctx, id)
	if err != nil {
		return "", err
	}
	if j.titles == nil {
		j.titles = map[string]string{}
	}
	j.titles[videoID] = video.Title
	return video.Title, nil
}

func (j *censorJob) writeBed(ctx context.Context, spans []censor.Span, dur float64) (string, error) {
	sample := audiobeds.File(j.opt.Clip)
	if sample == "" {
		return "", fmt.Errorf("censor sound %q is missing", j.opt.Clip)
	}
	f, err := os.CreateTemp("", "rewind-censor-*.wav")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	if err := writeCensorBed(ctx, sample, path, spans, dur); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	j.beds = append(j.beds, path)
	return path, nil
}

// writeCensorBed builds the replacement wav. A long swear list is several
// small graphs concatenated, because one graph with a filter per hit runs
// ffmpeg out of memory.
func writeCensorBed(ctx context.Context, sample, path string, spans []censor.Span, dur float64) error {
	const chunk = 32
	if len(spans) <= chunk {
		args, err := censor.BedArgs(sample, path, spans, dur)
		if err != nil {
			return err
		}
		if err := ffmpeg.RunArgs(ctx, args); err != nil {
			return fmt.Errorf("censor bed: %w", err)
		}
		return nil
	}
	dir, err := os.MkdirTemp("", "rewind-censor-bed-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	var list strings.Builder
	for i, piece := range censor.SplitBed(spans, dur, chunk) {
		part := filepath.Join(dir, fmt.Sprintf("part-%d.wav", i))
		args, err := censor.BedArgs(sample, part, piece.Spans, piece.End-piece.Start)
		if err != nil {
			return err
		}
		if err := ffmpeg.RunArgs(ctx, args); err != nil {
			return fmt.Errorf("censor bed: %w", err)
		}
		fmt.Fprintf(&list, "file '%s'\n", filepath.ToSlash(part))
	}
	listPath := filepath.Join(dir, "list.txt")
	if err := os.WriteFile(listPath, []byte(list.String()), 0o644); err != nil {
		return err
	}
	if err := ffmpeg.RunArgs(ctx, []string{"-hide_banner", "-y", "-f", "concat", "-safe", "0", "-i", listPath, "-c", "copy", path}); err != nil {
		return fmt.Errorf("censor bed: %w", err)
	}
	return nil
}

// applyClipExport mutes or replaces words in a single-input clip export.
// The returned function removes any temporary bed after ffmpeg exits.
func applyClipExport(ctx context.Context, q *db.Queries, cmd *ffmpeg.Command, spec []byte, format, inputPath, videoID string, start, dur float64) (func(), error) {
	noop := func() {}
	if format == "gif" || dur <= 0 || len(spec) == 0 {
		return noop, nil
	}
	var parsed ffmpeg.ExportSpec
	if err := json.Unmarshal(spec, &parsed); err != nil || parsed.Censor == nil || !parsed.Censor.Enabled {
		return noop, nil
	}
	parsed.Censor.Normalize()
	if err := parsed.Censor.Valid(); err != nil {
		return noop, err
	}
	probe, err := ffmpeg.Probe(ctx, inputPath)
	if err != nil {
		return noop, fmt.Errorf("censor probe: %w", err)
	}
	if probe.AudioStreams == 0 {
		slog.Warn("censor skipped, no audio", "video_id", videoID)
		return noop, nil
	}
	job := &censorJob{
		q:     q,
		opt:   *parsed.Censor,
		cues:  map[string][]storedCue{},
		known: map[string]bool{},
	}
	seg := &ffmpeg.Segment{
		HasAudio:     true,
		AudioFilters: append([]string{}, cmd.AudioFilterStrings()...),
		Duration:     time.Duration(dur * float64(time.Second)),
	}
	if err := job.apply(ctx, seg, videoID, time.Duration(start*float64(time.Second)), seg.Duration); err != nil {
		job.cleanup()
		return noop, err
	}
	if err := job.preflight(); err != nil {
		job.cleanup()
		return noop, err
	}
	if seg.CensorBed != "" {
		seg.AudioFilters = ffmpeg.RemoveLoudnormFilters(seg.AudioFilters)
		graph, maps := censor.MixGraph(cmd.VideoFilterStrings(), seg.AudioFilters, seg.CensorEnable, dur)
		cmd.UseFilterComplex([]string{seg.CensorBed}, graph, maps)
		return job.cleanup, nil
	}
	// Silence and tone were appended onto a copy of the filters. Keep the
	// measured loudnorm filters already on the command and add only the new tail.
	for _, filter := range seg.AudioFilters[len(cmd.AudioFilterStrings()):] {
		ffmpeg.AudioFilter(filter).Apply(cmd)
	}
	return job.cleanup, nil
}

// censorEvent is one flagged word on one cut. Span is set when the word was
// beeped. Untimed is set when that beep did not use a stored word time.
// Fail is set only for a placement error, not for a missing word time.
type censorEvent struct {
	Occurrence     *censor.Occurrence
	VideoID        string
	Word           string
	Source         float64
	Failed         bool
	ExportTime     float64
	CueEndTime     float64
	SourceMeasured bool
	Untimed        bool
	Fail           *FailedWord
	Span           *censor.Span
}

// censorPass is one segment's censor decision.
// Spans are the aligned windows handed to the audio filter.
type censorPass struct {
	Spans  []censor.Span
	Events []censorEvent
}

// segmentCensorSpans places flagged words on this ffmpeg segment.
// The segment timeline starts at zero. A flagged word with no usable word time is left in the audio.
func segmentCensorSpans(cues []censor.RichCue, opt censor.Options, start, dur time.Duration) ([]censor.Span, error) {
	stored := make([]storedCue, len(cues))
	for i, cue := range cues {
		stored[i] = storedCue{RichCue: cue}
	}
	pass, err := segmentCensorPass(stored, opt, "", start, dur, 0)
	return pass.Spans, err
}

// censorPlaybackSpeed is the rate the encoder applies to this segment's sound.
// Split audio and layout-only segments keep the stored window.
func censorPlaybackSpeed(seg *ffmpeg.Segment) float64 {
	if seg == nil || (seg.AudioSplit && seg.AudioDuration > 0) || seg.Layout != nil {
		return 0
	}
	return seg.Speed
}

func segmentCensorPass(cues []storedCue, opt censor.Options, videoID string, start, dur time.Duration, speed float64) (censorPass, error) {
	var pass censorPass
	if !opt.Enabled || dur <= 0 {
		return pass, nil
	}
	opt.Normalize()
	cut := censor.Cut{
		VideoID:     videoID,
		SourceStart: start.Seconds(),
		ExportStart: 0,
		Duration:    dur.Seconds(),
		Speed:       speed,
	}
	richCues := make([]censor.RichCue, len(cues))
	for i, cue := range cues {
		richCues[i] = cue.RichCue
	}
	resolution, err := stitch.ResolveCensorCut(richCues, opt, cut)
	if err != nil {
		return pass, fmt.Errorf("censor interval placement: %w", err)
	}
	if n := len(resolution.Unaligned); n > 0 {
		// Preserve skipped matches for preflight without claiming a beep.
		for _, match := range resolution.Unaligned {
			pass.Events = append(pass.Events, censorEvent{
				VideoID: videoID, Word: match.Word, Source: match.CueStart, Failed: true, Occurrence: match.Occurrence,
				ExportTime: max(0, (match.CueStart-cut.SourceStart)*cut.ExportScale()),
				CueEndTime: min(cut.Duration, (match.CueEnd-cut.SourceStart)*cut.ExportScale()),
			})
		}
		first := resolution.Unaligned[0]
		slog.Warn("censor found flagged words without a usable time", "video_id", videoID, "count", n, "word", first.Word, "cue_start", first.CueStart)
	}
	for _, interval := range resolution.Intervals {
		span := censor.Span{Start: float64(interval.StartUS) / 1e6, End: float64(interval.EndUS) / 1e6, Word: interval.Word, Kind: "word"}
		pass.Spans = append(pass.Spans, span)
		source := cut.SourceStart + (float64(interval.WordStartUS)/1e6-cut.ExportStart)/cut.ExportScale()
		pass.Events = append(pass.Events, censorEvent{
			VideoID: videoID, Word: interval.Word, Source: source, Span: &span, SourceMeasured: interval.SourceMeasured, Occurrence: interval.Occurrence,
		})
	}
	return pass, nil
}

func exportClock(sec float64) string {
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
		sec = 0
	}
	total := int(math.Round(sec))
	if total < 0 {
		total = 0
	}
	if total >= 3600 {
		h := total / 3600
		m := (total % 3600) / 60
		s := total % 60
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

func maskCaptionDocument(d stitch.Document, o censor.Options) stitch.Document {
	if !o.Enabled || len(d.Captions) == 0 {
		return d
	}
	o.Normalize()
	d.Captions = append([]stitch.Caption(nil), d.Captions...)
	for i := range d.Captions {
		c := d.Captions[i]
		c.Text = censor.MaskText(c.Text, o)
		if len(c.Words) > 0 {
			c.Words = append([]stitch.Word(nil), c.Words...)
			for j := range c.Words {
				c.Words[j].Text = censor.MaskText(c.Words[j].Text, o)
			}
		}
		d.Captions[i] = c
	}
	return d
}
