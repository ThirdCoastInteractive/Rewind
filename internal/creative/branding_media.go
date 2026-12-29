package creative

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os/exec"
	"strconv"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
)

type BrandingApply struct {
	ProjectID        string `json:"project_id"`
	ExpectedRevision *int64 `json:"expected_revision"`
	AssetID          string `json:"asset_id"`
	Version          int64  `json:"version"`
	Mode             string `json:"mode"`
	TargetSegment    string `json:"target_segment,omitempty"`
	DryRun           bool   `json:"dry_run,omitempty"`
	OperationKey     string `json:"operation_key"`
}

type brandProbe struct {
	width, height   int
	duration, audio int64
	hasAudio        bool
}

const brandFormats = "mov,matroska,webm,wav,mp3,flac,ogg,aac,mp4,m4a,3gp,3g2,mj2,image2,png_pipe,jpeg_pipe,webp_pipe"

// Verify the actual archive streams before relying on editable metadata. A
// false audio_included flag must never cause a second copy of a soundtrack.
func probeBrand(ctx context.Context, path string) (brandProbe, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out brandProbe
	var meta struct {
		Streams []struct {
			Type          string `json:"codec_type"`
			Duration      string
			Width, Height int
		}
		Format struct{ Duration string }
	}
	raw, e := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file,pipe", "-format_whitelist", brandFormats, "-show_entries", "stream=codec_type,width,height,duration:format=duration", "-of", "json", path).Output()
	if e != nil || json.Unmarshal(raw, &meta) != nil {
		return out, errors.New("could not read branding media streams")
	}
	for _, st := range meta.Streams {
		sec, _ := strconv.ParseFloat(st.Duration, 64)
		if sec <= 0 {
			sec, _ = strconv.ParseFloat(meta.Format.Duration, 64)
		}
		us := int64(math.Round(sec * 1e6))
		if st.Type == "audio" && !out.hasAudio {
			out.hasAudio = true
			out.audio = us
		}
		if st.Type == "video" && out.width == 0 {
			out.width, out.height, out.duration = st.Width, st.Height, us
		}
	}
	return out, nil
}

func (s Service) brandingPath(ctx context.Context, p Project, m *BrandingSource, archive bool) (string, error) {
	if m == nil {
		return "", ErrMissing
	}
	if archive && m.VideoID == "" {
		return "", errors.New("archive ingest required. Finish linking the media in Creative before applying")
	}
	if m.VideoID != "" && (archive || vstr(p.Items[m.ID].Data, "blob") == "") {
		return s.Source(ctx, Project{}, m.VideoID)
	}
	return s.Source(ctx, p, m.ID)
}

func (s Service) ApplyBranding(ctx context.Context, in BrandingApply) (stitch.EndCardDiff, error) {
	var empty stitch.EndCardDiff
	if in.ExpectedRevision == nil {
		return empty, errors.New("expected_revision required")
	}
	target, e := projectID(in.ProjectID)
	if e != nil {
		return empty, e
	}
	p, a, e := s.inspectBranding(ctx, BrandingSelection{in.AssetID, in.Version})
	if e != nil {
		return empty, e
	}
	if a.Role != "end_card" || a.Render == nil {
		return empty, errors.New("choose a rendered end card. Audio cues and designs are audition only")
	}
	if !accepted(p.Items[a.ItemID]) || !accepted(p.Items[a.Render.ID]) {
		return empty, errors.New("card and render must be approved or locked in Creative")
	}
	path, e := s.brandingPath(ctx, p, a.Render, true)
	if e != nil {
		return empty, e
	}
	probe, e := probeBrand(ctx, path)
	if e != nil {
		return empty, e
	}
	if probe.width == 0 || probe.duration <= 0 {
		return empty, errors.New("rendered video missing")
	}
	if a.DurationUS == 0 {
		a.DurationUS = probe.duration
	}
	if math.Abs(float64(a.DurationUS-probe.duration)) > 50000 {
		return empty, errors.New("video duration differs from the selected version")
	}
	if a.AudioMode == "unknown" {
		if probe.hasAudio {
			a.AudioMode = "included"
		} else {
			a.AudioMode = "silent"
		}
	}
	if probe.hasAudio != (a.AudioMode == "included") {
		return empty, errors.New("audio mismatch. Verify Sound included in Creative before applying")
	}
	media := stitch.EndCardMedia{Ref: stitch.BrandingRef{Role: a.Role, ProjectID: a.ProjectID, ItemID: a.ItemID, Version: a.Version, AudioMode: a.AudioMode},
		VideoID: a.Render.VideoID, Width: probe.width, Height: probe.height, DurationUS: a.DurationUS}
	if a.AudioMode == "paired" {
		if !accepted(p.Items[a.Cue.ID]) {
			return empty, errors.New("paired cue requires approval")
		}
		path, e = s.brandingPath(ctx, p, a.Cue, true)
		if e != nil {
			return empty, e
		}
		cue, e := probeBrand(ctx, path)
		if e != nil {
			return empty, e
		}
		media.CueVideoID = a.Cue.VideoID
		media.CueDurationUS = cue.audio
	}
	return stitch.NewStore(s.DB).PlaceEndCard(ctx, s.UserID, target, s.Actor, *in.ExpectedRevision, in.OperationKey, in.Mode, in.TargetSegment, in.DryRun, media)
}

// BrandingFile serves only a part linked to this version, never an arbitrary path.
func (s Service) BrandingFile(ctx context.Context, in BrandingSelection, part string) (string, error) {
	p, a, e := s.inspectBranding(ctx, in)
	if e != nil {
		return "", e
	}
	m := map[string]*BrandingSource{"artwork": a.Artwork, "cue": a.Cue, "video": a.Render}[part]
	return s.brandingPath(ctx, p, m, part == "video" && m != nil && m.VideoID != "")
}

// Browsing a collection can request several waveform thumbnails at once.
var brandingPreviewSlots = make(chan struct{}, 3)

// PreviewBranding returns a bounded audition, also used for waveform images.
// No guide coordinates are passed to the encoder.
func (s Service) PreviewBranding(ctx context.Context, in BrandingSelection, part string) (Result, error) {
	p, a, e := s.inspectBranding(ctx, in)
	if e != nil {
		return Result{}, e
	}
	out := Result{Value: a}
	select {
	case brandingPreviewSlots <- struct{}{}:
		defer func() { <-brandingPreviewSlots }()
	case <-ctx.Done():
		return out, ctx.Err()
	}
	if part == "artwork" || (part == "" && a.Render == nil && a.Cue == nil && a.Artwork != nil) {
		path, e := s.brandingPath(ctx, p, a.Artwork, false)
		if e != nil {
			return out, e
		}
		out.Media, e = renderExcerpt(ctx, []string{"-protocol_whitelist", "file,pipe", "-format_whitelist", brandFormats, "-i", path, "-frames:v", "1", "-vf", "scale=640:-2", "-c:v", "png", "-f", "image2pipe"})
		out.MIME = "image/png"
		return out, e
	}
	if part != "" && part != "waveform" && part != "cue" && part != "thumbnail" {
		return out, errors.New("unknown branding preview part")
	}
	video := a.Render != nil && part != "cue" && part != "waveform"
	src := a.Cue
	if video {
		src = a.Render
	}
	path, e := s.brandingPath(ctx, p, src, video && src.VideoID != "")
	if e != nil {
		return out, e
	}
	duration := a.DurationUS
	if duration <= 0 || duration > 120e6 {
		duration = 120e6
	}
	input := func(file string) []string {
		return []string{"-protocol_whitelist", "file,pipe", "-format_whitelist", brandFormats, "-t", audioSeconds(duration), "-i", file}
	}
	args := input(path)
	switch {
	case part == "waveform":
		out.MIME = "image/png"
		args = append(args, "-filter_complex", "aformat=channel_layouts=mono,aresample=8000,showwavespic=s=600x94:colors=0x63d3c2:scale=sqrt", "-frames:v", "1", "-c:v", "png", "-f", "image2pipe")
	case part == "thumbnail":
		out.MIME = "image/jpeg"
		args = append(args, "-frames:v", "1", "-vf", "scale=360:-2", "-c:v", "mjpeg", "-f", "image2pipe")
	case video:
		audio := "0:a:0?"
		if a.AudioMode == "paired" {
			probe, e := probeBrand(ctx, path)
			if e != nil {
				return out, e
			}
			if probe.hasAudio {
				return out, errors.New("video already contains sound. Verify Sound included in Creative")
			}
			cue, e := s.brandingPath(ctx, p, a.Cue, false)
			if e != nil {
				return out, e
			}
			args = append(args, input(cue)...)
			audio = "1:a:0"
		}
		args = append(args, "-map", "0:v:0", "-map", audio, "-vf", "scale=640:360:force_original_aspect_ratio=decrease:force_divisible_by=2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "veryfast", "-crf", "26", "-ac", "2", "-c:a", "aac", "-movflags", "frag_keyframe+empty_moov", "-f", "mp4")
		out.MIME = "video/mp4"
	default:
		args = append(args, "-vn", "-ac", "2", "-b:a", "128k", "-f", "mp3")
		out.MIME = "audio/mpeg"
	}
	out.Media, e = renderExcerpt(ctx, args)
	return out, e
}
