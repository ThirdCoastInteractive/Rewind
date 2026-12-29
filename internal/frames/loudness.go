package frames

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// RMSPoint is the full-scale RMS amplitude for one source second.
type RMSPoint struct {
	Second float64 `json:"second"`
	RMS    float64 `json:"rms"`
}

var loudnessMemo = struct {
	sync.Mutex
	values  map[string][]RMSPoint
	order   []string
	flights map[string]chan struct{}
}{values: map[string][]RMSPoint{}, flights: map[string]chan struct{}{}}

// Loudness returns one-second RMS buckets cached by the source media fingerprint.
func Loudness(ctx context.Context, asset Asset) ([]RMSPoint, error) {
	if strings.TrimSpace(asset.File) == "" {
		return nil, errors.New("loudness requires an archived media file")
	}
	key := MediaFingerprint(asset)
	for {
		loudnessMemo.Lock()
		if points, ok := loudnessMemo.values[key]; ok {
			out := append([]RMSPoint(nil), points...)
			loudnessMemo.Unlock()
			return out, nil
		}
		if ch := loudnessMemo.flights[key]; ch != nil {
			loudnessMemo.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-ch:
				continue
			}
		}
		ch := make(chan struct{})
		loudnessMemo.flights[key] = ch
		loudnessMemo.Unlock()
		points, err := extractLoudness(ctx, asset.File)
		loudnessMemo.Lock()
		if err == nil {
			loudnessMemo.values[key] = append([]RMSPoint(nil), points...)
			loudnessMemo.order = append(loudnessMemo.order, key)
			for len(loudnessMemo.order) > 64 {
				old := loudnessMemo.order[0]
				loudnessMemo.order = loudnessMemo.order[1:]
				delete(loudnessMemo.values, old)
			}
		}
		delete(loudnessMemo.flights, key)
		close(ch)
		loudnessMemo.Unlock()
		return points, err
	}
}

func extractLoudness(ctx context.Context, path string) ([]RMSPoint, error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg unavailable for loudness extraction: %w", err)
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-v", "error", "-i", filepath.Clean(path), "-map", "0:a:0?", "-vn", "-ac", "1", "-ar", "8000", "-f", "f32le", "pipe:1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	points, readErr := readRMSBuckets(stdout, 8000)
	_ = stdout.Close()
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, readErr
	}
	if waitErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("ffmpeg loudness extraction failed: %s", strings.TrimSpace(stderr.String()))
	}
	if len(points) == 0 {
		return nil, errors.New("media has no decodable audio samples")
	}
	return points, nil
}

func readRMSBuckets(r io.Reader, samplesPerSecond int) ([]RMSPoint, error) {
	if samplesPerSecond < 1 {
		return nil, errors.New("invalid loudness sample rate")
	}
	buf := make([]byte, samplesPerSecond*4)
	points := make([]RMSPoint, 0)
	for second := 0; ; second++ {
		n, err := io.ReadFull(r, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return nil, err
		}
		if n == 0 {
			break
		}
		if n%4 != 0 {
			return nil, errors.New("truncated float audio sample")
		}
		var sum float64
		count := n / 4
		for i := 0; i < count; i++ {
			v := float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[i*4:])))
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, errors.New("nonfinite audio sample")
			}
			sum += v * v
		}
		points = append(points, RMSPoint{Second: float64(second), RMS: min(1, math.Sqrt(sum/float64(count)))})
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
	}
	return points, nil
}
