package ffmpeg

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// MeasureIntegratedLoudness reads the integrated loudness of the rendered file.
// It deliberately analyzes the completed export, after its mix and normalization.
func MeasureIntegratedLoudness(ctx context.Context, path string) (float64, error) {
	if strings.TrimSpace(path) == "" {
		return 0, fmt.Errorf("loudness measurement requires an output path")
	}
	measureCtx, cancel := context.WithTimeout(ctx, loudnessMeasureBudget(path))
	defer cancel()
	// Measure only. loudnorm also resamples to 192 kHz and normalizes the
	// entire file, needlessly occupying an export worker after encoding.
	result := RunArgsCapture(measureCtx, []string{"-hide_banner", "-nostats", "-i", path, "-map", "0:a:0", "-vn", "-sn", "-dn", "-af", "ebur128=metadata=1:peak=none,ametadata=mode=print:key=lavfi.r128.I", "-f", "null", "-"})
	if result.Err != nil {
		return 0, fmt.Errorf("measure rendered loudness: %w", result.Err)
	}
	return parseEBUIntegrated(result.Logs)
}

// loudnessMeasureBudget is how long ebur128 may read a finished export.
// A fixed five minutes often expires on a one-to-two hour file, so the
// measurement is skipped and the export is stored without loudness.
// The estimate treats the file as 192 kbps and allows twenty seconds of
// wall clock per media minute, with a floor and a cap. A timeout still
// only logs a warning; it does not fail the export.
func loudnessMeasureBudget(path string) time.Duration {
	const minBudget = 10 * time.Minute
	const maxBudget = 2 * time.Hour
	info, err := os.Stat(path)
	if err != nil || info.Size() < 1 {
		return minBudget
	}
	minutes := float64(info.Size()) / (192000.0 / 8.0 * 60.0)
	budget := time.Duration(minutes * 20 * float64(time.Second))
	if budget < minBudget {
		return minBudget
	}
	if budget > maxBudget {
		return maxBudget
	}
	return budget
}

func parseEBUIntegrated(logs string) (float64, error) {
	const key = "lavfi.r128.I="
	index := strings.LastIndex(logs, key)
	if index < 0 {
		return 0, fmt.Errorf("ffmpeg integrated loudness metadata missing")
	}
	fields := strings.Fields(logs[index+len(key):])
	if len(fields) == 0 {
		return 0, fmt.Errorf("ffmpeg integrated loudness value missing")
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= -70 {
		return 0, fmt.Errorf("ffmpeg integrated loudness is invalid: %q", fields[0])
	}
	return value, nil
}

// LoudnessSummary is an ebur128 measurement. Integrated and short-term values are LUFS.
// TruePeakDB is dBTP. Peak dBFS from a waveform is not this measurement.
type LoudnessSummary struct {
	IntegratedLUFS float64
	LoudnessRange  float64
	TruePeakDB     float64
	ShortTermLUFS  []float64
	ShortTermMax   float64
}

// ParseEBUSummary reads the ebur128 summary and short-term S: samples from an ffmpeg log.
func ParseEBUSummary(logs string) (LoudnessSummary, error) {
	var summary LoudnessSummary
	integrated, ok := ebuLabeled(logs, "I:")
	if !ok {
		value, err := parseEBUIntegrated(logs)
		if err != nil {
			return LoudnessSummary{}, err
		}
		integrated = value
	}
	summary.IntegratedLUFS = integrated
	if lra, ok := ebuLabeled(logs, "LRA:"); ok {
		summary.LoudnessRange = lra
	}
	if peak, ok := ebuLabeled(logs, "Peak:"); ok {
		summary.TruePeakDB = peak
	} else {
		return LoudnessSummary{}, fmt.Errorf("ffmpeg true peak missing")
	}
	for _, line := range strings.Split(logs, "\n") {
		fields := strings.Fields(line)
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] != "S:" {
				continue
			}
			value, err := strconv.ParseFloat(strings.TrimRight(fields[i+1], ","), 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= -70 {
				continue
			}
			summary.ShortTermLUFS = append(summary.ShortTermLUFS, value)
			if len(summary.ShortTermLUFS) == 1 || value > summary.ShortTermMax {
				summary.ShortTermMax = value
			}
		}
	}
	return summary, nil
}

func ebuLabeled(logs, label string) (float64, bool) {
	index := strings.LastIndex(logs, label)
	if index < 0 {
		return 0, false
	}
	fields := strings.Fields(logs[index+len(label):])
	if len(fields) == 0 {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimRight(fields[0], ","), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

// MeasureFileLoudness runs ebur128 on one media range.
// start and duration trim the file. A non-zero gainDB is applied before the meter.
func MeasureFileLoudness(ctx context.Context, path string, start, duration time.Duration, gainDB float64) (LoudnessSummary, error) {
	if strings.TrimSpace(path) == "" {
		return LoudnessSummary{}, fmt.Errorf("loudness measurement requires a media path")
	}
	args := []string{"-hide_banner", "-nostats"}
	if start > 0 {
		args = append(args, "-ss", formatDurationPrecise(start))
	}
	args = append(args, "-i", path)
	if duration > 0 {
		args = append(args, "-t", formatDurationPrecise(duration))
	}
	filter := "ebur128=peak=true:framelog=verbose"
	if gainDB != 0 {
		filter = fmt.Sprintf("volume=%.4fdB,%s", gainDB, filter)
	}
	args = append(args, "-vn", "-sn", "-dn", "-af", filter, "-f", "null", "-")
	measureCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result := RunArgsCapture(measureCtx, args)
	if result.Err != nil {
		return LoudnessSummary{}, fmt.Errorf("measure loudness: %w", result.Err)
	}
	return ParseEBUSummary(result.Logs)
}

func parseLoudnormIntegrated(logs string) (float64, error) {
	start, end := strings.LastIndex(logs, "{"), strings.LastIndex(logs, "}")
	if start < 0 || end <= start {
		return 0, fmt.Errorf("ffmpeg loudnorm measurement JSON missing")
	}
	var stats struct {
		InputI json.RawMessage `json:"input_i"`
	}
	if err := json.Unmarshal([]byte(logs[start:end+1]), &stats); err != nil {
		return 0, fmt.Errorf("parse ffmpeg loudnorm measurement: %w", err)
	}
	if len(stats.InputI) == 0 || strings.TrimSpace(string(stats.InputI)) == "null" {
		return 0, fmt.Errorf("ffmpeg loudnorm measurement has no integrated loudness")
	}
	var value float64
	if err := json.Unmarshal(stats.InputI, &value); err != nil {
		var text string
		if string(stats.InputI) == "null" || len(stats.InputI) == 0 {
			return 0, fmt.Errorf("ffmpeg loudnorm measurement has no integrated loudness")
		}
		if err := json.Unmarshal(stats.InputI, &text); err != nil {
			return 0, fmt.Errorf("parse integrated loudness: %w", err)
		}
		value, err = strconv.ParseFloat(text, 64)
		if err != nil {
			return 0, fmt.Errorf("parse integrated loudness %q: %w", text, err)
		}
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("ffmpeg returned non-finite integrated loudness")
	}
	return value, nil
}
