package creative

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/image/draw"
	"thirdcoast.systems/rewind/internal/frames"
)

func init() {
	register("visual_sound", "Prepare a take_id's audio as an editable audio_mix item, with rhythmic passages to check for unrequested music. Preserves the video. Apply the returned mix separately.", false, visualSound)
	register("visual_inspect", "Inspect up to 30 seconds from source_id (video UUID or media ID). Optional start_us, duration_us, aspect (width/height), reference_id, shot_id, ocr=true. Returns timestamped heuristic review cues and a contact sheet. OCR requires local Tesseract.", false, visualInspect)
}

func visualSound(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	take := p.Items[vstr(a, "take_id")]
	if take.Kind != "take" {
		return Result{}, errors.New("select a video take")
	}
	source := vstr(take.Data, "media_id")
	if source == "" {
		source = vstr(take.Data, "video_id")
	}
	shot := p.Items[vstr(take.Data, "shot_id")]
	window := audioWindow{Source: source, Duration: min(int64(vnum(shot.Data, "duration_us")), 600e6)}
	if window.Duration < 100000 {
		return Result{}, errors.New("choose a shot of at least 0.1 seconds")
	}
	report, err := window.analyze(ctx, s, p)
	if err != nil {
		return Result{}, errors.New("cannot analyze this take, check the audio stream")
	}
	pulses := []tempoRegion{}
	for _, r := range report.Tempo {
		if r.BPM > 0 && r.Confidence >= .5 {
			pulses = append(pulses, r)
		}
	}
	name := take.Name + " · production sound"
	clip := audioClip{Source: source, Name: name, Duration: report.Duration}
	mix := Item{ID: uuid.NewString(), Name: name, Kind: "audio_mix", Status: "draft", Refs: []string{take.ID}, Data: map[string]any{"title": name, "clips": []audioClip{clip}}}
	if p.Items[source].ID != "" {
		mix.Refs = vadd(mix.Refs, source)
	}
	return Result{Value: map[string]any{"mix": mix, "rhythmic_sections": pulses, "method": "Regular pulses can indicate music or repeated effects. Audition before mixing."}}, nil
}

type visualIssue struct {
	At      int64  `json:"at_us"`
	Kind    string `json:"kind"`
	Message string `json:"suggestion"`
}

const sampleSize = 96 * 54
const stepUS = 250000

// Consecutive luma differences are review hints, never identity or intent labels.
func visualIssues(raw, ref []byte, start int64) []visualIssue {
	issues := []visualIssue{}
	add := func(at int64, kind, msg string) {
		if len(issues) < 24 {
			issues = append(issues, visualIssue{at, kind, msg})
		}
	}
	still, different := 0, 0
	var previous []byte
	for n := 0; n < len(raw)/sampleSize; n++ {
		at := start + int64(n)*stepUS
		frame := raw[n*sampleSize : (n+1)*sampleSize]
		mean, diff, drift, edge := 0., 0., 0., 0.
		for j, p := range frame {
			mean += float64(p)
			if previous != nil {
				diff += math.Abs(float64(p) - float64(previous[j]))
			}
			if len(ref) == sampleSize {
				drift += math.Abs(float64(p) - float64(ref[j]))
			}
			if j%96 > 0 {
				edge += math.Abs(float64(p) - float64(frame[j-1]))
			}
		}
		if mean/sampleSize < 4 || mean/sampleSize > 251 {
			if still == 0 {
				add(at, "blank", "Check intentional black or white frames and regenerate missing content.")
			}
		}
		if previous != nil {
			if diff/sampleSize < 1.1 {
				still++
			} else {
				still = 0
			}
			if still == 3 {
				add(at-3*stepUS, "freeze", "Check for held frames and shorten the hold or add motion.")
			}
			if diff/sampleSize > 54 {
				add(at, "abrupt_change", "Check for a cut, morph or flash. Anchor the preceding frame if unintentional.")
			}
			if edge/sampleSize > 56 {
				add(at, "noise", "Review this high-frequency frame for corruption or over-sharpening.")
			}
		}
		if drift/sampleSize > 48 {
			different++
		} else {
			different = 0
		}
		if different == 3 {
			add(at-2*stepUS, "reference_drift", "Compare composition, light and character details against the reference. Recheck blocking or use a closer keyframe.")
		}
		previous = frame
	}
	return issues
}

func visualInspect(ctx context.Context, s Service, p Project, a map[string]any) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	id := vstr(a, "source_id")
	path, err := s.Source(ctx, p, id)
	if err != nil {
		return Result{}, err
	}
	start, duration := int64(vnum(a, "start_us")), int64(vnum(a, "duration_us"))
	if duration == 0 {
		duration = 30e6
	}
	if start < 0 || start > 1e13 || duration < stepUS || duration > 30e6 {
		return Result{}, errors.New("choose a nonnegative start and 0.25–30 seconds")
	}
	var meta struct {
		Streams []struct {
			Width, Height int
			Type          string `json:"codec_type"`
		}
		Format struct{ Duration string }
	}
	b, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file,pipe", "-show_entries", "stream=width,height,codec_type:format=duration", "-of", "json", path).Output()
	if err != nil || json.Unmarshal(b, &meta) != nil {
		return Result{}, errors.New("cannot read video metadata")
	}
	width, height, audio := 0, 0, false
	for _, st := range meta.Streams {
		if st.Type == "audio" {
			audio = true
		}
		if st.Type == "video" && width == 0 {
			width, height = st.Width, st.Height
		}
	}
	if width == 0 || height == 0 {
		return Result{}, errors.New("select a video source")
	}
	raw, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-threads", "2", "-protocol_whitelist", "file,pipe", "-ss", fmt.Sprintf("%.6f", float64(start)/1e6), "-i", path, "-t", fmt.Sprintf("%.6f", float64(duration)/1e6), "-an", "-vf", "fps=4,scale=96:54,format=gray", "-frames:v", "120", "-f", "rawvideo", "pipe:1").Output()
	if err != nil || len(raw) < sampleSize {
		return Result{}, errors.New("no frames in inspection range")
	}
	var ref []byte
	if rid := vstr(a, "reference_id"); rid != "" {
		img, err := visualImage(ctx, s, p, rid)
		if err != nil {
			return Result{}, err
		}
		source, err := jpeg.Decode(bytes.NewReader(img))
		if err != nil {
			return Result{}, err
		}
		scaled := image.NewGray(image.Rect(0, 0, 96, 54))
		draw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), source, source.Bounds(), draw.Src, nil)
		ref = scaled.Pix
	}
	issues := visualIssues(raw, ref, start)
	if ratio := vnum(a, "aspect"); ratio > 0 && math.Abs(float64(width)/float64(height)/ratio-1) > 0.02 {
		issues = append(issues, visualIssue{start, "aspect", "Reframe to the requested aspect ratio before conforming."})
	}
	if shot := p.Items[vstr(a, "shot_id")]; shot.Kind == "shot" {
		if int64(vnum(shot.Data, "duration_us")) > int64(len(raw)/sampleSize)*stepUS+stepUS && int64(len(raw)/sampleSize)*stepUS < duration {
			issues = append(issues, visualIssue{start, "duration", "Take ends early. Extend the generation or revise the cut."})
		}
	}
	times := []float64{float64(start) / 1e6}
	for _, issue := range issues {
		if len(times) < 7 && issue.At > start {
			times = append(times, float64(issue.At)/1e6)
		}
	}
	if len(times) == 1 && len(raw) >= sampleSize*3 {
		times = append(times, float64(start+int64(len(raw)/sampleSize/2)*stepUS)/1e6, float64(start+int64(len(raw)/sampleSize-1)*stepUS)/1e6)
	}
	batch, err := frames.Default.Get(ctx, frames.Asset{ID: id, File: path, Directory: filepath.Dir(path)}, times, "detail", 720)
	if err != nil {
		return Result{}, err
	}
	ocr := "disabled"
	if a["ocr"] == true {
		ocr = "sampled"
		for _, f := range batch {
			if len(f.JPEG) == 0 {
				continue
			}
			cmd := exec.CommandContext(ctx, "tesseract", "stdin", "stdout", "--psm", "11")
			cmd.Stdin = bytes.NewReader(f.JPEG)
			text, err := cmd.Output()
			if err != nil {
				ocr = "unavailable"
				break
			}
			if t := strings.TrimSpace(string(text)); len(t) > 2 {
				issues = append(issues, visualIssue{int64(f.Sample * 1e6), "possible_text", "Review detected text: " + t[:min(96, len(t))]})
			}
		}
	}
	sheet, _, err := frames.ContactSheet(batch, true)
	if err != nil {
		return Result{}, err
	}
	report := map[string]any{"issues": issues, "width": width, "height": height, "has_audio": audio, "duration": meta.Format.Duration, "samples": len(raw) / sampleSize, "ocr": ocr, "sample_times": times, "method": "4 fps luma comparison. Composition changes can mimic identity drift. Manually review faces, unwanted music and shot intent."}
	return Result{MIME: "image/jpeg", Media: sheet, Value: report}, nil
}
