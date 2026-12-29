package encode

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestRepairMixedAudioPreservesVideoAndChecksBothChannels(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool)
		}
	}
	for _, mode := range []string{"silence", "tone"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mix.mp4")
			run := func(args ...string) []byte {
				out, err := exec.Command("ffmpeg", append([]string{"-v", "error"}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("%s %v", out, err)
				}
				return out
			}
			run("-f", "lavfi", "-i", "color=s=64x64:r=25:d=3", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=3", "-c:v", "mpeg4", "-c:a", "aac", "-ac", "2", path)
			hash := func(stream string) []byte {
				return run("-i", path, "-map", "0:"+stream, "-c", "copy", "-f", "hash", "-")
			}
			picture, sound := hash("v"), hash("a")
			ctx := context.Background()
			j := &censorJob{opt: censor.Options{Enabled: true, Mode: mode, ToneHz: 1000}, result: CensorResult{
				WordsFlagged: 1, WordsAligned: 1, Spans: []CensorSpan{{Start: .3, End: .9, SourceMeasured: true}},
			}}
			j.verifyOutput(ctx, path, []CensorSpan{{Start: 1.4, End: 2}})
			if !j.canRepairAudio() {
				t.Fatalf("missed leak: %+v", j.result.AudioVerification)
			}
			j.result.UnconfirmedWords = []FailedWord{{Word: "disputed"}}
			if j.canRepairAudio() {
				t.Fatal("signal retry must not resolve timing disagreements")
			}
			j.result.UnconfirmedWords = nil
			lost := errors.New("lease lost")
			if err := j.repairAudio(ctx, path, func() error { return lost }); !errors.Is(err, lost) || !bytes.Equal(hash("a"), sound) || j.censorResult().Status != "failed" {
				t.Fatalf("failed to retain original on lost lease: %v", err)
			}
			if err := j.repairAudio(ctx, path, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			r := j.censorResult()
			if r.Status != "ok" || r.BeforeAudioRepair == nil || r.BeforeAudioRepair.Status != "failed" || r.AudioVerification.Checked != 2 || j.canRepairAudio() {
				t.Fatalf("repair evidence %+v", r)
			}
			if !bytes.Equal(picture, hash("v")) || bytes.Equal(sound, hash("a")) {
				t.Fatal("wrong streams changed")
			}
		})
	}
}
