package encode

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func (j *censorJob) canRepairAudio() bool {
	r := j.result
	v := r.AudioVerification
	if !j.opt.Enabled || j.failed || r.BeforeAudioRepair != nil || v == nil ||
		v.Status != "failed" || len(v.Failures) == 0 || len(v.Skipped) != 0 ||
		(j.opt.Mode != "silence" && j.opt.Mode != "tone") {
		return false
	}
	// Signal repair cannot establish where speech occurred.
	return len(r.UnconfirmedWords) == 0 && len(r.UnalignedWords) == 0 &&
		len(r.FailedWords) == 0 && len(r.FallbackWords) == 0 && r.WordsAligned == r.WordsFlagged
}

// Retry only failed intervals on the composed soundtrack. Keep the original
// until all intervals pass again and the worker still owns this export.
func (j *censorJob) repairAudio(ctx context.Context, path string, checkClaim func() error) error {
	if !j.canRepairAudio() || !strings.EqualFold(filepath.Ext(path), ".mp4") {
		return fmt.Errorf("not an eligible audio repair")
	}
	old, err := ffmpeg.Probe(ctx, path)
	if err != nil {
		return err
	}
	if old.VideoStreams != 1 || old.AudioStreams != 1 || old.AudioChannels != 2 || old.AudioCodec != "aac" {
		return fmt.Errorf("expected an MP4 export with stereo AAC")
	}
	var failed []censor.Span
	for _, f := range j.result.AudioVerification.Failures {
		if f.End > old.Duration || f.Start < 0 || f.Start >= f.End {
			return fmt.Errorf("failure outside rendered media")
		}
		failed = append(failed, censor.Span{Start: f.Start, End: f.End})
	}
	spans := censor.ForAudio(failed)
	filter := censor.SilenceFilter(spans)
	if j.opt.Mode == "tone" {
		filter = censor.ToneFilter(spans, j.opt.ToneHz)
	}
	if filter == "" {
		return fmt.Errorf("missing repair intervals")
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".censor-repair-*.mp4")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Close(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-y", "-i", path, "-map", "0", "-c", "copy", "-c:a", "aac", "-b:a", "256k", "-af", filter, "-movflags", "+faststart", name)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("repair soundtrack: %w: %.500s", err, out)
	}
	next, err := ffmpeg.Probe(ctx, name)
	if err != nil {
		return err
	}
	if old.VideoCodec != next.VideoCodec || old.Width != next.Width || old.Height != next.Height ||
		old.AudioSampleRate != next.AudioSampleRate || next.AudioChannels != 2 || math.Abs(old.Duration-next.Duration) > .04 {
		return fmt.Errorf("stream layout or duration changed during repair")
	}
	if err = ffmpeg.CheckExportAVStart(ctx, name); err != nil {
		return err
	}
	candidate := *j
	candidate.verifyOutput(ctx, name, j.result.ManualSpans)
	if candidate.censorResult().Status != "ok" {
		return fmt.Errorf("repaired audio did not pass all checks")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = checkClaim(); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	j.result.BeforeAudioRepair = j.result.AudioVerification
	j.result.AudioVerification = candidate.result.AudioVerification
	return nil
}
