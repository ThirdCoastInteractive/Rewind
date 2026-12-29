package ffmpeg

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"strconv"
)

// MaxAVStartSkew is the largest audio start_time (and |audio-video| start
// difference) an export may have. Above this, YouTube and most players open
// the clip silent (bug N-104).
const MaxAVStartSkew = 0.05

// StreamStarts holds the first-stream start_time per media type, in seconds.
type StreamStarts struct {
	Video    float64
	Audio    float64
	HasVideo bool
	HasAudio bool
}

// ProbeStreamStarts runs ffprobe for stream start_time values.
func ProbeStreamStarts(ctx context.Context, path string) (StreamStarts, error) {
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error",
		"-show_entries", "stream=codec_type,start_time", "-of", "json", path)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return StreamStarts{}, fmt.Errorf("ffprobe start_time: %w: %s", err, stderr.String())
	}
	return parseStreamStarts(stdout.Bytes())
}

func parseStreamStarts(raw []byte) (StreamStarts, error) {
	var out struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			StartTime string `json:"start_time"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return StreamStarts{}, fmt.Errorf("ffprobe start_time: parse: %w", err)
	}
	var s StreamStarts
	for _, st := range out.Streams {
		v, err := strconv.ParseFloat(st.StartTime, 64)
		if err != nil {
			v = 0 // "N/A" -> treat as 0
		}
		switch st.CodecType {
		case "video":
			if !s.HasVideo {
				s.Video, s.HasVideo = v, true
			}
		case "audio":
			if !s.HasAudio {
				s.Audio, s.HasAudio = v, true
			}
		}
	}
	return s, nil
}

// CheckAVStart returns a descriptive error when the audio stream starts
// late (start_time > MaxAVStartSkew) or drifts from the video start by more
// than MaxAVStartSkew. Outputs without audio pass.
func (s StreamStarts) CheckAVStart() error {
	if !s.HasAudio {
		return nil
	}
	if s.Audio > MaxAVStartSkew {
		return fmt.Errorf("audio stream starts late: audio start_time=%.3fs (max %.2fs, video start_time=%.3fs)", s.Audio, MaxAVStartSkew, s.Video)
	}
	if s.HasVideo && math.Abs(s.Audio-s.Video) > MaxAVStartSkew {
		return fmt.Errorf("audio/video start mismatch: audio=%.3fs video=%.3fs (|diff| %.3fs > %.2fs)", s.Audio, s.Video, math.Abs(s.Audio-s.Video), MaxAVStartSkew)
	}
	return nil
}

// CheckExportAVStart probes path and applies CheckAVStart.
func CheckExportAVStart(ctx context.Context, path string) error {
	s, err := ProbeStreamStarts(ctx, path)
	if err != nil {
		return err
	}
	return s.CheckAVStart()
}
