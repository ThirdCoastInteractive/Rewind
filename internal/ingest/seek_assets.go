package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/captions"
)

type seekLevelSpec struct {
	Name            string  `json:"name"`
	IntervalSeconds float64 `json:"interval_seconds"`
	ThumbWidth      int     `json:"thumb_width"`
	ThumbHeight     int     `json:"thumb_height"`
	Cols            int     `json:"cols"`
	Rows            int     `json:"rows"`
	VTTPath         string  `json:"vtt_path"`
}

type seekManifest struct {
	Format string          `json:"format"`
	Levels []seekLevelSpec `json:"levels"`
}

var (
	seekFormatV1     = "rewind-seek-v1"
	waveformFormatV1 = "rewind-waveform-v1" // referenced by other file
	reSeekLevelSafe  = regexp.MustCompile(`^[a-z0-9_-]+$`)
	seekBaseLevels   = []seekLevelSpec{
		{
			Name:            "coarse",
			IntervalSeconds: 30,
			ThumbWidth:      96,
			ThumbHeight:     54,
			Cols:            12,
			Rows:            10,
			VTTPath:         "levels/coarse/seek.vtt",
		},
		{
			Name:            "medium",
			IntervalSeconds: 10,
			ThumbWidth:      160,
			ThumbHeight:     90,
			Cols:            10,
			Rows:            10,
			VTTPath:         "levels/medium/seek.vtt",
		},
		{
			Name:            "fine",
			IntervalSeconds: 1,
			ThumbWidth:      160,
			ThumbHeight:     90,
			Cols:            10,
			Rows:            10,
			VTTPath:         "levels/fine/seek.vtt",
		},
	}
)

func seekLevelsFromEnv(contexts ...context.Context) []seekLevelSpec {
	var ctx context.Context
	if len(contexts) > 0 {
		ctx = contexts[0]
	}
	levels := make([]seekLevelSpec, 0, 3)
	levels = append(levels, seekBaseLevels...)
	if v := strings.TrimSpace(runtimecfg.Env(ctx, "SEEK_ENABLE_XFINE")); v == "1" || strings.EqualFold(v, "true") {
		levels = append(levels, seekLevelSpec{
			Name:            "x-fine",
			IntervalSeconds: 0.5,
			ThumbWidth:      120,
			ThumbHeight:     68,
			Cols:            12,
			Rows:            10,
			VTTPath:         "levels/x-fine/seek.vtt",
		})
	}
	if v := strings.TrimSpace(runtimecfg.Env(ctx, "SEEK_ENABLE_XXFINE")); v == "1" || strings.EqualFold(v, "true") {
		levels = append(levels, seekLevelSpec{
			Name:            "xx-fine",
			IntervalSeconds: 0.25,
			ThumbWidth:      96,
			ThumbHeight:     54,
			Cols:            12,
			Rows:            10,
			VTTPath:         "levels/xx-fine/seek.vtt",
		})
	}
	if v := strings.TrimSpace(runtimecfg.Env(ctx, "SEEK_ENABLE_XXXFINE")); v == "1" || strings.EqualFold(v, "true") {
		levels = append(levels, seekLevelSpec{
			Name:            "xxx-fine",
			IntervalSeconds: 0.1,
			ThumbWidth:      80,
			ThumbHeight:     45,
			Cols:            12,
			Rows:            10,
			VTTPath:         "levels/xxx-fine/seek.vtt",
		})
	}
	return levels
}

func seekDirForVideoPath(videoPath string) (string, error) {
	videoPath = strings.TrimSpace(videoPath)
	if videoPath == "" {
		return "", errors.New("missing video path")
	}
	return seekDirForVideoDir(filepath.Dir(videoPath))
}

func seekDirForVideoDir(videoDir string) (string, error) {
	videoDir = strings.TrimSpace(videoDir)
	if videoDir == "" {
		return "", errors.New("missing video dir")
	}
	return filepath.Join(videoDir, "seek"), nil
}

func loadSeekManifest(path string) (*seekManifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m seekManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if strings.TrimSpace(m.Format) == "" {
		return nil, errors.New("missing format")
	}
	return &m, nil
}

func writeSeekManifest(path string, levels []seekLevelSpec) error {
	m := seekManifest{Format: seekFormatV1, Levels: levels}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0644)
}

// seekVerifyError is a published level the verifier still rejects.
// The ingest job must fail with the level names and must not be marked succeeded.
type seekVerifyError struct {
	Levels []string
}

func (e *seekVerifyError) Error() string {
	if e == nil || len(e.Levels) == 0 {
		return "verifier rejected seek"
	}
	return "verifier rejected seek: " + strings.Join(e.Levels, ", ")
}

// seekCheckDuration is the duration shared by generation and catchup when the
// archive already knows one. Unknown duration is 0 so the 2ms cue-end check
// is skipped instead of compared with a second probe.
func seekCheckDuration(durationSeconds *int32) float64 {
	if durationSeconds != nil && *durationSeconds > 0 {
		return float64(*durationSeconds)
	}
	return 0
}

// verifySeekAssetsDetailed checks every configured level and referenced sprite.
// duration is seekCheckDuration of the known length; 0 skips the cue-end check.
func verifySeekAssetsDetailed(videoPath string, duration float64, contexts ...context.Context) (map[string]bool, error) {
	return verifySeekLevels(videoPath, seekLevelsFromEnv(contexts...), duration)
}

func verifySeekLevels(videoPath string, expected []seekLevelSpec, duration float64) (map[string]bool, error) {
	seekDir, err := seekDirForVideoPath(videoPath)
	if err != nil {
		return nil, err
	}
	manifest, err := loadSeekManifest(filepath.Join(seekDir, "seek.json"))
	if err != nil {
		return nil, err
	}
	if manifest.Format != seekFormatV1 {
		return nil, errors.New("unsupported seek manifest format")
	}
	levels := make(map[string]bool, len(expected))
	for _, want := range expected {
		levels[want.Name] = false
		for _, stored := range manifest.Levels {
			if stored == want {
				levels[want.Name] = verifySeekLevel(seekDir, want, duration)
				break
			}
		}
	}
	return levels, nil
}

func verifySeekLevel(seekDir string, level seekLevelSpec, duration float64) bool {
	if !reSeekLevelSafe.MatchString(level.Name) || level.IntervalSeconds <= 0 || level.ThumbWidth <= 0 || level.ThumbHeight <= 0 || level.Cols <= 0 || level.Rows <= 0 {
		return false
	}
	vttPath := filepath.Join(seekDir, filepath.FromSlash(level.VTTPath))
	file, err := os.Open(vttPath)
	if err != nil {
		return false
	}
	doc, parseErr := captions.Parse(file)
	_ = file.Close()
	if parseErr != nil || len(doc.Cues) == 0 {
		return false
	}
	end := doc.Cues[len(doc.Cues)-1].End
	if duration > 0 && math.Abs(duration-end) > .002 {
		return false
	}
	if len(doc.Cues) != seekCueCount(end, level.IntervalSeconds) {
		return false
	}
	previousSheet := -1
	for index, cue := range doc.Cues {
		sheet, x, y := seekCellOrigin(index, level.Cols, level.Rows, level.ThumbWidth, level.ThumbHeight)
		want := fmt.Sprintf("seek-%03d.jpg#xywh=%d,%d,%d,%d", sheet, x, y, level.ThumbWidth, level.ThumbHeight)
		if cue.Text != want || math.Abs(cue.Start-float64(index)*level.IntervalSeconds) > .002 || math.Abs(cue.End-math.Min(end, float64(index+1)*level.IntervalSeconds)) > .002 {
			return false
		}
		if sheet != previousSheet {
			if !completeJPEG(filepath.Join(filepath.Dir(vttPath), fmt.Sprintf("seek-%03d.jpg", sheet))) {
				return false
			}
			previousSheet = sheet
		}
	}
	return true
}

func ensureSeekAssets(ctx context.Context, ffmpegSrc, videoDir string, durationSeconds *int32) (bool, error) {
	return ensureSeekAssetsWithRunner(ctx, ffmpegSrc, videoDir, durationSeconds, runFFmpegSeekSheets)
}

func ensureSeekAssetsWithRunner(ctx context.Context, ffmpegSrc, videoDir string, durationSeconds *int32, runSheets func(context.Context, string, seekLevelSpec, string) error) (bool, error) {
	seekDir, err := seekDirForVideoDir(videoDir)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(seekDir, 0755); err != nil {
		return false, fmt.Errorf("mkdir seek dir: %w", err)
	}

	manifestPath := filepath.Join(seekDir, "seek.json")
	levels := seekLevelsFromEnv(ctx)
	dur, err := resolveDurationSeconds(ctx, ffmpegSrc, durationSeconds)
	if err != nil {
		return false, err
	}

	// Check which levels currently exist. Only a level that verifies is kept.
	existingLevels := make(map[string]bool)
	verified := map[string]bool{}
	if m, err := loadSeekManifest(manifestPath); err == nil && m.Format == seekFormatV1 {
		detailed, err := verifySeekLevels(filepath.Join(videoDir, "x"), levels, dur)
		if err == nil {
			existingLevels = detailed
		}
	}
	for _, lvl := range levels {
		if existingLevels[lvl.Name] {
			verified[lvl.Name] = true
		}
	}
	writeReady := func() error {
		ready := make([]seekLevelSpec, 0, len(levels))
		for _, lvl := range levels {
			if verified[lvl.Name] {
				ready = append(ready, lvl)
			}
		}
		return writeSeekManifest(manifestPath, ready)
	}

	// Determine which levels need to be generated
	levelsToGenerate := []seekLevelSpec{}
	for _, lvl := range levels {
		if !existingLevels[lvl.Name] {
			levelsToGenerate = append(levelsToGenerate, lvl)
		}
	}

	// If all levels exist, we're done
	if len(levelsToGenerate) == 0 {
		return false, nil
	}

	// Each finished level is published on its own. Work files live under
	// {videoDir}/.seek-work so a restart keeps closed sheets.
	for i, lvl := range levelsToGenerate {
		if err := ctx.Err(); err != nil {
			return true, err
		}
		levelCtx := withSeekLevelProgress(ctx, len(levels)-len(levelsToGenerate)+i, len(levels))
		if !reSeekLevelSafe.MatchString(lvl.Name) {
			return true, fmt.Errorf("invalid seek level name: %q", lvl.Name)
		}
		if lvl.IntervalSeconds <= 0 || lvl.ThumbWidth <= 0 || lvl.ThumbHeight <= 0 || lvl.Cols <= 0 || lvl.Rows <= 0 {
			return true, fmt.Errorf("invalid seek level: %+v", lvl)
		}

		workDir := seekWorkDir(videoDir, lvl.Name)
		if err := os.MkdirAll(workDir, 0755); err != nil {
			return true, fmt.Errorf("mkdir seek work dir: %w", err)
		}
		pattern := filepath.Join(workDir, "seek-%03d.jpg")
		if err := runSheets(levelCtx, ffmpegSrc, lvl, pattern); err != nil {
			return true, fmt.Errorf("generate seek sheets for level %s: %w", lvl.Name, err)
		}
		if err := ctx.Err(); err != nil {
			return true, err
		}
		if err := validateSeekSheetSet(workDir, lvl, dur); err != nil {
			return true, fmt.Errorf("validate seek sheets for level %s: %w", lvl.Name, err)
		}
		if err := writeSeekVTT(filepath.Join(workDir, "seek.vtt"), lvl, dur); err != nil {
			return true, fmt.Errorf("write seek vtt for level %s: %w", lvl.Name, err)
		}
		sheets := seekSheetCount(seekCueCount(dur, lvl.IntervalSeconds), lvl.Cols*lvl.Rows)
		if err := publishSeekLevel(ctx, workDir, seekDir, lvl, sheets); err != nil {
			return true, fmt.Errorf("publish seek level %s: %w", lvl.Name, err)
		}
		if !verifySeekLevel(seekDir, lvl, dur) {
			delete(verified, lvl.Name)
			if err := writeReady(); err != nil {
				return true, fmt.Errorf("write seek manifest: %w", err)
			}
			return true, &seekVerifyError{Levels: []string{lvl.Name}}
		}
		verified[lvl.Name] = true
		if err := writeReady(); err != nil {
			return true, fmt.Errorf("write seek manifest: %w", err)
		}
		setIngestPercent(ctx, 100*float64(len(verified))/float64(len(levels)))
		if err := os.RemoveAll(workDir); err != nil {
			return true, fmt.Errorf("remove seek work dir: %w", err)
		}
	}

	return true, nil
}

// finishSeekAssets generates seek sheets, then requires every configured level
// to verify. succeeded is false when err is set, including a skipped level.
func finishSeekAssets(ctx context.Context, ffmpegSrc, videoDir string, durationSeconds *int32, runSheets func(context.Context, string, seekLevelSpec, string) error) (succeeded bool, err error) {
	if _, err := ensureSeekAssetsWithRunner(ctx, ffmpegSrc, videoDir, durationSeconds, runSheets); err != nil {
		return false, err
	}
	missing, err := unverifiedSeekLevels(ctx, videoDir, durationSeconds)
	if err != nil {
		return false, err
	}
	if len(missing) > 0 {
		return false, &seekVerifyError{Levels: missing}
	}
	return true, nil
}

func unverifiedSeekLevels(ctx context.Context, videoDir string, durationSeconds *int32) ([]string, error) {
	levels := seekLevelsFromEnv(ctx)
	got, err := verifySeekLevels(filepath.Join(videoDir, "x"), levels, seekCheckDuration(durationSeconds))
	if err != nil {
		return nil, err
	}
	missing := make([]string, 0)
	for _, lvl := range levels {
		if !got[lvl.Name] {
			missing = append(missing, lvl.Name)
		}
	}
	return missing, nil
}

func seekCueCount(durationSeconds, interval float64) int {
	if durationSeconds <= 0 || interval <= 0 {
		return 0
	}
	cueCount := int(durationSeconds / interval)
	if durationSeconds-interval*float64(cueCount) > 0.0001 {
		cueCount++
	}
	if cueCount < 1 {
		cueCount = 1
	}
	return cueCount
}

func seekSheetCount(cueCount, framesPerSheet int) int {
	if cueCount < 1 || framesPerSheet < 1 {
		return 0
	}
	return (cueCount + framesPerSheet - 1) / framesPerSheet
}

func seekWorkDir(videoDir, level string) string {
	return filepath.Join(videoDir, ".seek-work", level)
}

func publishSeekLevel(ctx context.Context, workDir, seekDir string, lvl seekLevelSpec, sheets int) error {
	if sheets < 1 {
		return errors.New("seek level produced no sheets")
	}
	levelDir := filepath.Join(seekDir, filepath.Dir(filepath.FromSlash(lvl.VTTPath)))
	staged := make([]string, 0, sheets+1)
	targets := make([]string, 0, sheets+1)
	for i := 0; i < sheets; i++ {
		name := fmt.Sprintf("seek-%03d.jpg", i)
		staged = append(staged, filepath.Join(workDir, name))
		targets = append(targets, filepath.Join(levelDir, name))
	}
	staged = append(staged, filepath.Join(workDir, "seek.vtt"))
	targets = append(targets, filepath.Join(seekDir, filepath.FromSlash(lvl.VTTPath)))
	return publishStagedAssets(ctx, staged, targets)
}

func validateSeekSheetSet(levelDir string, lvl seekLevelSpec, durationSeconds float64) error {
	interval := float64(lvl.IntervalSeconds)
	if durationSeconds <= 0 || interval <= 0 || lvl.Cols <= 0 || lvl.Rows <= 0 {
		return errors.New("invalid duration or sheet grid")
	}
	cueCount := seekCueCount(durationSeconds, interval)
	framesPerSheet := lvl.Cols * lvl.Rows
	expectedSheets := seekSheetCount(cueCount, framesPerSheet)
	for index := 0; index < expectedSheets; index++ {
		path := filepath.Join(levelDir, fmt.Sprintf("seek-%03d.jpg", index))
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("expected sprite %s: %w", filepath.Base(path), err)
		}
		if !completeJPEG(path) {
			return fmt.Errorf("expected sprite %s to be a complete JPEG", filepath.Base(path))
		}
	}
	return nil
}

func runFFmpegSeekSheets(ctx context.Context, videoPath string, lvl seekLevelSpec, outPattern string) error {
	dur, err := resolveDurationSeconds(ctx, videoPath, nil)
	if err != nil {
		return err
	}
	gop := probeKeyframeGap(ctx, videoPath)
	return generateSeekSheets(ctx, videoPath, filepath.Dir(outPattern), lvl, dur, gop, runFFmpegArgs)
}

func writeSeekVTT(path string, lvl seekLevelSpec, durationSeconds float64) error {
	if durationSeconds <= 0 {
		return errors.New("invalid duration")
	}
	interval := float64(lvl.IntervalSeconds)
	if interval <= 0 {
		return errors.New("invalid interval")
	}
	framesPerSheet := float64(lvl.Cols * lvl.Rows)
	if framesPerSheet <= 0 {
		return errors.New("invalid grid")
	}
	cueCount := seekCueCount(durationSeconds, interval)
	if cueCount < 1 {
		return errors.New("invalid duration")
	}

	var b strings.Builder
	b.WriteString("WEBVTT\n\n")
	b.WriteString("NOTE ")
	b.WriteString(seekFormatV1)
	b.WriteString(" interval=")
	b.WriteString(strconv.FormatFloat(lvl.IntervalSeconds, 'f', -1, 64))
	b.WriteString("s size=")
	b.WriteString(strconv.Itoa(lvl.ThumbWidth))
	b.WriteString("x")
	b.WriteString(strconv.Itoa(lvl.ThumbHeight))
	b.WriteString(" grid=")
	b.WriteString(strconv.Itoa(lvl.Cols))
	b.WriteString("x")
	b.WriteString(strconv.Itoa(lvl.Rows))
	b.WriteString("\n\n")

	for i := 0; i < cueCount; i++ {
		start := float64(i) * interval
		end := start + interval
		if end > durationSeconds {
			end = durationSeconds
		}
		sheetIndex := int(float64(i) / framesPerSheet)
		cell := i % int(framesPerSheet)
		xCell := cell % lvl.Cols
		yCell := cell / lvl.Cols
		x := xCell * lvl.ThumbWidth
		y := yCell * lvl.ThumbHeight

		b.WriteString(formatVTTTime(start))
		b.WriteString(" --> ")
		b.WriteString(formatVTTTime(end))
		b.WriteString("\n")
		b.WriteString(fmt.Sprintf("seek-%03d.jpg#xywh=%d,%d,%d,%d\n\n", sheetIndex, x, y, lvl.ThumbWidth, lvl.ThumbHeight))
	}

	return os.WriteFile(path, []byte(b.String()), 0644)
}

func formatVTTTime(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	totalMillis := int64(seconds * 1000)
	h := totalMillis / (3600 * 1000)
	m := (totalMillis / (60 * 1000)) % 60
	s := (totalMillis / 1000) % 60
	ms := totalMillis % 1000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, ms)
}

func resolveDurationSeconds(ctx context.Context, videoPath string, durationSeconds *int32) (float64, error) {
	if d := seekCheckDuration(durationSeconds); d > 0 {
		return d, nil
	}
	// Fallback to ffprobe.
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		videoPath,
	)
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe duration: %w", err)
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return 0, errors.New("ffprobe returned empty duration")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("parse ffprobe duration: %w", err)
	}
	if v <= 0 {
		return 0, errors.New("invalid ffprobe duration")
	}
	return v, nil
}
