package creative

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func init() {
	register("audio_align", "Align lyrics to a source with WhisperX. source, text, language (default en), start_us?, duration_us? (up to 110s), optional transcript to compare against. Returns words, estimated syllables and omissions, repeats and ad-lib candidates.", false, audioAlign)
	register("audio_duck", "Build editable clip-relative music volume points under speech. source, start_us?, duration_us?, depth_db? (default 12), protect?:[{start_us,end_us}]. Uses archived speech or supplied speech:[{start_us,end_us}]. Times in source microseconds.", false, audioDuck)
}

type audioRange struct {
	Start int64 `json:"start_us"`
	End   int64 `json:"end_us"`
}

// Call only after Source has authorized the actual video (including token scope).
func audioTranscript(ctx context.Context, s Service, p Project, w audioWindow) (string, []audioRange) {
	id, err := musicSource(p, w.Source)
	if err != nil {
		return "", nil
	}
	if item, ok := p.Items[id]; ok {
		id = vstr(item.Data, "video_id")
	}
	uid, err := projectID(id)
	if err != nil {
		return "", nil
	}
	// An uploaded take can also point at an archived copy. Resolve the
	// latter independently before accessing its transcript.
	if _, err = s.Source(ctx, Project{}, uid.String()); err != nil {
		return "", nil
	}
	raw, err := s.DB.Queries(ctx).GetVideoTranscriptCues(ctx, uid)
	if err != nil {
		return "", nil
	}
	cues, err := censor.LoadRich(raw)
	if err != nil {
		return "", nil
	}
	var ranges []audioRange
	var lines []string
	for _, cue := range cues {
		start, end := int64(cue.Start*1e6), int64(cue.End*1e6)
		if end <= w.Start || start >= w.Start+w.Duration || strings.TrimSpace(cue.Text) == "" {
			continue
		}
		var words []string
		for _, word := range cue.Words {
			if word.Start == nil || word.End == nil || word.Text == "" {
				continue
			}
			lo, hi := int64(*word.Start*1e6), int64(*word.End*1e6)
			if hi <= lo || hi <= w.Start || lo >= w.Start+w.Duration {
				continue
			}
			ranges = append(ranges, audioRange{lo, hi})
			words = append(words, word.Text)
		}
		if len(words) == 0 {
			ranges = append(ranges, audioRange{start, end})
			lines = append(lines, cue.Text)
		} else {
			lines = append(lines, strings.Join(words, " "))
		}
	}
	return strings.Join(lines, " "), ranges
}

var lyricToken = regexp.MustCompile("[\\pL\\pN']+")
var lyricDirection = regexp.MustCompile("\\[[^\\]]*\\]")
var lyricVowel = regexp.MustCompile("(?i)[aeiouy]+")

// LCS keeps repeated choruses in order and leaves insertions distinct from
// untimed words. These are transcript differences, not pronunciation verdicts.
func audioDifferences(text, recorded string) []string {
	a := lyricToken.FindAllString(strings.ToLower(strings.ReplaceAll(text, "’", "'")), 1000)
	b := lyricToken.FindAllString(strings.ToLower(strings.ReplaceAll(recorded, "’", "'")), 1000)
	if len(b) == 0 {
		return nil
	}
	d := make([][]int, len(a)+1)
	for i := len(a); i >= 0; i-- {
		d[i] = make([]int, len(b)+1)
		if i == len(a) {
			continue
		}
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				d[i][j] = 1 + d[i+1][j+1]
			} else {
				d[i][j] = max(d[i+1][j], d[i][j+1])
			}
		}
	}
	var notes []string
	for i, j := 0, 0; i < len(a) || j < len(b); {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			i++
			j++
		case i < len(a) && (j == len(b) || d[i+1][j] >= d[i][j+1]):
			notes = append(notes, fmt.Sprintf("Possible omission at word %d: %s", i+1, a[i]))
			i++
		default:
			label := "Possible ad-lib"
			repeated := 0
			for n := 1; n <= min(32, j, len(b)-j); n++ {
				if strings.Join(b[j-n:j], " ") == strings.Join(b[j:j+n], " ") {
					repeated = n
				}
			}
			if repeated > 0 {
				notes = append(notes, fmt.Sprintf("Repeat at transcript word %d: %s", j+1, strings.Join(b[j:j+repeated], " ")))
				j += repeated
				continue
			}
			notes = append(notes, fmt.Sprintf("%s at transcript word %d: %s", label, j+1, b[j]))
			j++
		}
	}
	return notes
}

// The alignment sidecar only reads files inside its downloads mount. Stage
// the authorized excerpt there, including context, never the full upload.
func alignRecording(ctx context.Context, path, text, language string, w audioWindow) (alignment.Result, error) {
	root := os.Getenv("DOWNLOADS_DIR")
	if root == "" {
		root = "/downloads"
	}
	dir, err := os.MkdirTemp(root, ".creative-align-*")
	if err != nil {
		return alignment.Result{}, errors.New("alignment scratch space in downloads is unavailable")
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	excerpt := filepath.Join(dir, "cue.wav")
	base := max(0, w.Start-2500000)
	length := w.Start - base + w.Duration + 2500000
	args := append([]string{"-v", "error", "-nostdin"}, audioInput(path, base, length)...)
	args = append(args, "-map", "0:a:0", "-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", "-t", audioSeconds(length), excerpt)
	if err := exec.CommandContext(ctx, "ffmpeg", args...).Run(); err != nil {
		return alignment.Result{}, errors.New("cannot decode alignment excerpt")
	}
	out, err := alignment.FromEnv().AlignPartial(ctx, alignment.Request{AudioPath: excerpt, Text: text, Language: language, StartUS: w.Start - base, EndUS: w.Start - base + w.Duration})
	if err != nil {
		return alignment.Result{}, errors.New("WhisperX alignment unavailable. Check the alignment service, shared downloads mount, language and selection")
	}
	for i := range out.Words {
		token := &out.Words[i]
		if token.Untimed {
			continue
		}
		token.StartUS = max(w.Start, base+token.StartUS)
		token.EndUS = min(w.Start+w.Duration, base+token.EndUS)
		if token.EndUS <= token.StartUS {
			token.Untimed = true
		}
	}
	return out, nil
}

func (a audioReport) syllables(w stitch.Word) []audioRange {
	n := max(1, len(lyricVowel.FindAllString(w.Text, 12)))
	var spans []audioRange
	step := (w.EndUS - w.StartUS) / int64(n)
	start := w.StartUS
	for i := 1; i < n && step >= 30000; i++ {
		center := w.StartUS + step*int64(i)
		split := center
		valley := 2.
		for t := center - step/3; t <= center+step/3; t += 10000 {
			k := int((t - a.Start) / 10000)
			if k >= 0 && k < len(a.frames) && a.frames[k].rms < valley {
				valley = a.frames[k].rms
				split = t
			}
		}
		spans = append(spans, audioRange{start, split})
		start = split
	}
	return append(spans, audioRange{start, w.EndUS})
}

func audioAlign(ctx context.Context, s Service, p Project, in map[string]any) (Result, error) {
	var args struct {
		audioWindow
		Text       string `json:"text"`
		Transcript string `json:"transcript"`
		Language   string `json:"language"`
	}
	if err := audioDecode(in, &args); err != nil {
		return Result{}, err
	}
	if args.Duration == 0 {
		args.Duration = 30e6
	}
	if args.Language == "" {
		args.Language = "en"
	}
	text := lyricDirection.ReplaceAllString(args.Text, " ")
	if args.Start < 0 || args.Start > 7*86400e6 || args.Duration > 110e6 || args.Duration < 100000 || len(text) > 10000 || alignment.TokenCount(text) == 0 || alignment.TokenCount(text) > 1000 {
		return Result{}, errors.New("align 1–1000 words over 0.1–110s")
	}
	path, err := s.Source(ctx, p, args.Source)
	if err != nil {
		return Result{}, err
	}
	report, err := args.audioWindow.analyzeFile(ctx, path)
	if err != nil {
		return Result{}, err
	}
	aligned, err := alignRecording(ctx, path, text, args.Language, report.audioWindow)
	if err != nil {
		return Result{}, err
	}
	if args.Transcript == "" {
		args.Transcript, _ = audioTranscript(ctx, s, p, args.audioWindow)
	}
	notes := audioDifferences(text, args.Transcript)
	if args.Transcript == "" {
		notes = append(notes, "No independent transcript for checking omissions or ad-libs")
	}
	var words []stitch.Word
	var confidence []*float64
	var missing []int
	var syllables [][]audioRange
	for index, token := range aligned.Words {
		if token.Untimed || token.EndUS <= token.StartUS {
			notes = append(notes, fmt.Sprintf("Untimed word %d: %s", index+1, token.Text))
			missing = append(missing, index+1)
			continue
		}
		if token.Score != nil && *token.Score < .45 {
			notes = append(notes, "Check pronunciation or timing: "+token.Text)
		}
		word := stitch.Word{Text: token.Text, StartUS: token.StartUS, EndUS: token.EndUS}
		words = append(words, word)
		confidence = append(confidence, token.Score)
		syllables = append(syllables, report.syllables(word))
	}
	return Result{Value: map[string]any{"words": words, "confidence": confidence, "untimed_indices": missing, "estimated_syllables": syllables, "review": notes}}, nil
}

func audioDuck(ctx context.Context, s Service, p Project, in map[string]any) (Result, error) {
	var args struct {
		audioWindow
		Speech  []audioRange `json:"speech"`
		Protect []audioRange `json:"protect"`
		Depth   float64      `json:"depth_db"`
	}
	if err := audioDecode(in, &args); err != nil {
		return Result{}, err
	}
	if args.Duration == 0 {
		args.Duration = 30e6
	}
	if args.Depth == 0 {
		args.Depth = 12
	}
	if args.Start < 0 || args.Start > 7*86400e6 || args.Duration < 1000 || args.Duration > 600e6 || args.Depth < 1 || args.Depth > 36 || len(args.Protect) > 1000 {
		return Result{}, errors.New("ducking needs a 1ms–600s range and 1–36 dB depth")
	}
	if len(args.Speech) == 0 {
		if _, err := s.Source(ctx, p, args.Source); err != nil {
			return Result{}, err
		}
		_, args.Speech = audioTranscript(ctx, s, p, args.audioWindow)
		if len(args.Speech) == 0 {
			return Result{}, errors.New("no transcript in range. Supply speech intervals or transcribe this source")
		}
	}
	if len(args.Speech) > 2000 {
		return Result{}, errors.New("select fewer speech intervals")
	}
	// Coalesce nearby words before punching holes for protected music.
	mask := make([]bool, (args.Duration+9999)/10000)
	for i, ranges := range [][]audioRange{args.Speech, args.Protect} {
		for _, r := range ranges {
			if r.End <= r.Start || r.Start < 0 || r.End > 7*86400e6 {
				return Result{}, errors.New("invalid speech or protected range")
			}
			for k := max(0, (r.Start-args.Start)/10000); k < min(int64(len(mask)), (r.End-args.Start+9999)/10000); k++ {
				mask[k] = i == 0
			}
		}
		if i == 0 {
			last := -100
			for j, v := range mask {
				if v {
					if j-last < 35 {
						for k := last + 1; k < j; k++ {
							mask[k] = true
						}
					}
					last = j
				}
			}
		}
	}
	var points []stitch.AutomationPoint
	for i := 0; i < len(mask); {
		if !mask[i] {
			i++
			continue
		}
		j := i + 1
		for j < len(mask) && mask[j] {
			j++
		}
		start, end := int64(i)*10000, min(args.Duration, int64(j)*10000)
		ramp := min((end-start)/3, 60000)
		if ramp > 0 {
			points = append(points, stitch.AutomationPoint{TimeUS: start}, stitch.AutomationPoint{TimeUS: start + ramp, Value: -args.Depth}, stitch.AutomationPoint{TimeUS: end - min(200000, (end-start)/3), Value: -args.Depth}, stitch.AutomationPoint{TimeUS: end})
		}
		i = j
	}
	if len(points) > 64 {
		return Result{}, errors.New("more than 16 separate speech regions. Split the clip first")
	}
	return Result{Value: map[string]any{"volume": points}}, nil
}
