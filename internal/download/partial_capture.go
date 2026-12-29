package download

import (
	"context"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// abandonPartialCapture reports a failed download that must not be closed as
// a finished video. A known source more than two minutes longer than the
// prefix is incomplete. A probed video with no audio is incomplete. Unknown
// duration and unknown audio keep the previous close behavior.
func abandonPartialCapture(sourceSeconds, prefixSeconds float64, audioKnown, audioMissing bool) bool {
	if audioKnown && audioMissing {
		return true
	}
	if sourceSeconds > 120 && prefixSeconds+120 < sourceSeconds {
		return true
	}
	return false
}

func partialCaptureIncomplete(ctx context.Context, destDir string, sourceSeconds float64) bool {
	prefix := 0.0
	audioKnown := false
	audioMissing := false
	cands, err := captureCandidates(destDir)
	if err == nil && len(cands) > 0 {
		if path, ok := growingCapturePath(cands); ok {
			probe, probeErr := ffmpeg.Probe(ctx, path)
			if probeErr == nil && probe != nil {
				audioKnown = true
				prefix = probe.Duration
				hasVideo := probe.VideoStreams > 0 || probe.VideoCodec != ""
				audioMissing = hasVideo && probe.AudioCodec == ""
			}
		}
	}
	return abandonPartialCapture(sourceSeconds, prefix, audioKnown, audioMissing)
}
