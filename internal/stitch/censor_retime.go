package stitch

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
)

const (
	// censorPlaybackAlignTimeout bounds one cached censor alignment request.
	// CPU WhisperX model load plus ffmpeg extraction and alignment on long cues
	// can exceed 20s, especially when two cue requests share the aligner lock.
	censorPlaybackAlignTimeout = 3 * time.Minute
	// censorPlaybackWindowUS is the farthest a proxy window can sit from the
	// playhead. The proxy is at most 4s and can lie entirely to one side.
	censorPlaybackWindowUS = int64(4_000_000)
)

// RetimeFlaggedCues returns the cues already stored on the transcript.
// Playback and export beep those word times. Sending the cue through the
// aligner moves the beep onto neighboring speech. The transcript row is not
// written.
func RetimeFlaggedCues(_ context.Context, _ cueAligner, raw []byte, _, _ string, _ censor.Options, _ []censor.Cut) []censor.RichCue {
	original, err := censor.LoadRich(raw)
	if err != nil {
		return nil
	}
	return original
}

// RetimeVideoCues returns the stored cues for one video. It does not write
// the transcript and it does not call the aligner.
func RetimeVideoCues(ctx context.Context, document Document, videoID string, raw []byte, path, lang string, opt censor.Options) []censor.RichCue {
	var cuts []censor.Cut
	for _, cut := range resolvedCensorCuts(document) {
		if cut.VideoID == videoID {
			cuts = append(cuts, cut)
		}
	}
	return RetimeFlaggedCues(ctx, nil, raw, path, lang, opt, cuts)
}

// selectCensorPlaybackCues records overlapping cues whose flagged word has no
// stored time. Playback does not send those cues to the aligner.
func selectCensorPlaybackCues(t *alignmentTranscript, options censor.Options, cut censor.Cut) error {
	for i, cue := range t.cues {
		if cue.End < cut.SourceStart-1.25 || cue.Start > cut.SourceStart+cut.Duration+1.25 {
			continue
		}
		if !cueHasUntimedFlaggedWord(cue, options) {
			continue
		}
		t.align[i] = struct{}{}
	}
	return nil
}

func playbackCutsNear(d Document, frameUS, padUS int64) []censor.Cut {
	lo, hi := frameUS-padUS, frameUS+padUS
	if lo < 0 {
		lo = 0
	}
	var cuts []censor.Cut
	for _, resolved := range Resolve(d) {
		seg := resolved.Segment
		if seg.VideoID == "" || seg.Type == "gap" || resolved.EndUS <= seg.StartUS {
			continue
		}
		if resolved.EndUS <= lo || seg.StartUS >= hi {
			continue
		}
		overlapLo := seg.StartUS
		if overlapLo < lo {
			overlapLo = lo
		}
		overlapHi := resolved.EndUS
		if overlapHi > hi {
			overlapHi = hi
		}
		if overlapHi <= overlapLo {
			continue
		}
		sourceStart := seg.SourceInUS + (overlapLo - seg.StartUS)
		cuts = append(cuts, censor.Cut{
			SegmentID:   seg.ID,
			VideoID:     seg.VideoID,
			SourceStart: float64(sourceStart) / 1e6,
			ExportStart: float64(overlapLo) / 1e6,
			Duration:    float64(overlapHi-overlapLo) / 1e6,
		})
	}
	return cuts
}

// retimeFramePlayback keeps the intervals already resolved from stored word
// times. A second aligner pass moves those beeps off the speech.
func (s *Store) retimeFramePlayback(_ context.Context, snap RenderSnapshot) RenderSnapshot {
	return snap
}

type cachingAligner struct {
	inner cueAligner
	cache sync.Map
}

func (c *cachingAligner) Align(ctx context.Context, req alignment.Request) (alignment.Result, error) {
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%s", req.AudioPath, req.Language, req.StartUS, req.EndUS, req.Text)
	if v, ok := c.cache.Load(key); ok {
		cached := v.(alignment.Result)
		cached.Words = append([]alignment.Word(nil), cached.Words...)
		return cached, nil
	}
	ctx, cancel := context.WithTimeout(ctx, censorPlaybackAlignTimeout)
	defer cancel()
	result, err := c.inner.Align(ctx, req)
	if err != nil {
		return alignment.Result{}, err
	}
	stored := result
	stored.Words = append([]alignment.Word(nil), result.Words...)
	c.cache.Store(key, stored)
	result.Words = append([]alignment.Word(nil), result.Words...)
	return result, nil
}

type partialCueAligner interface {
	AlignPartial(context.Context, alignment.Request) (alignment.Result, error)
}

func (c *cachingAligner) Measure(ctx context.Context, req alignment.Request, padUS int64) ([]alignment.Word, error) {
	inner, ok := c.inner.(wordalign.Measurer)
	if !ok {
		return nil, fmt.Errorf("alignment: source word measurement unavailable")
	}
	return inner.Measure(ctx, req, padUS)
}

func (c *cachingAligner) AlignPartial(ctx context.Context, req alignment.Request) (alignment.Result, error) {
	inner, ok := c.inner.(partialCueAligner)
	if !ok {
		return alignment.Result{}, fmt.Errorf("alignment: partial alignment unsupported")
	}
	key := fmt.Sprintf("partial\x00%s\x00%s\x00%d\x00%d\x00%s", req.AudioPath, req.Language, req.StartUS, req.EndUS, req.Text)
	if v, ok := c.cache.Load(key); ok {
		cached := v.(alignment.Result)
		cached.Words = append([]alignment.Word(nil), cached.Words...)
		return cached, nil
	}
	ctx, cancel := context.WithTimeout(ctx, censorPlaybackAlignTimeout)
	defer cancel()
	result, err := inner.AlignPartial(ctx, req)
	if err != nil {
		return alignment.Result{}, err
	}
	stored := result
	stored.Words = append([]alignment.Word(nil), result.Words...)
	c.cache.Store(key, stored)
	result.Words = append([]alignment.Word(nil), result.Words...)
	return result, nil
}

var (
	playbackAlignerOnce sync.Once
	playbackAlignerVal  cueAligner
)

func playbackCensorAligner() cueAligner {
	playbackAlignerOnce.Do(func() {
		client := alignment.FromEnv()
		client.HTTP = &http.Client{Timeout: 15 * time.Minute}
		playbackAlignerVal = &cachingAligner{inner: client}
	})
	return playbackAlignerVal
}
