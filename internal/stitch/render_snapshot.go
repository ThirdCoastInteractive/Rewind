package stitch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
	ffmpegfonts "thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

// ResolvedRenderSegment is a render-time segment with absolute timeline bounds.
type ResolvedRenderSegment struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	Text        string          `json:"text,omitempty"`
	ClipID      string          `json:"clip_id,omitempty"`
	VideoID     string          `json:"video_id,omitempty"`
	ExportJobID string          `json:"export_job_id,omitempty"`
	StartUS     int64           `json:"start_us"`
	DurationUS  int64           `json:"duration_us"`
	SourceInUS  int64           `json:"source_in_us"`
	Legacy      json.RawMessage `json:"legacy,omitempty"`
	Transition  *Transition     `json:"transition,omitempty"`
	Layout      *TeaserLayout   `json:"layout,omitempty"`
	Crops       []CameraCrop    `json:"crops,omitempty"`
	Shots       []CameraShot    `json:"shots,omitempty"`
	ClipStartUS int64           `json:"clip_start_us,omitempty"`
	GainDB      float64         `json:"gain_db,omitempty"`
	GainDBSet   bool            `json:"gain_db_set,omitempty"`
	AudioSplit  bool            `json:"audio_split,omitempty"`
	AudioInUS   int64           `json:"audio_in_us,omitempty"`
	AudioOutUS  int64           `json:"audio_out_us,omitempty"`
}

// RenderSnapshot is the immutable input passed to a future renderer.
type RenderSnapshot struct {
	// Render-only output window when a range includes part of a timed effect.
	EffectTrimStartUS    int64                   `json:"effect_trim_start_us,omitempty"`
	EffectTrimDurationUS int64                   `json:"effect_trim_duration_us,omitempty"`
	Document             Document                `json:"document"`
	Timeline             Timeline                `json:"timeline"`
	Resolved             []ResolvedRenderSegment `json:"resolved"`
	Options              RenderOptions           `json:"options"`
	Assets               []json.RawMessage       `json:"assets,omitempty"`
	Fonts                []FontReference         `json:"fonts,omitempty"`
}

// FontReference identifies an immutable installed font file.
type FontReference struct {
	Family string `json:"family"`
	Hash   string `json:"hash"`
	Path   string `json:"path"`
	Data   []byte `json:"data"`
}

// BuildRenderSnapshot freezes canonical state and render options for a job.
func BuildRenderSnapshot(d Document, o RenderOptions, renderKind ...string) (RenderSnapshot, error) {
	if err := Validate(d); err != nil {
		return RenderSnapshot{}, err
	}
	kind := ""
	if len(renderKind) > 0 {
		kind = renderKind[0]
	}
	if err := validateRenderOptionsForKind(o, d, kind); err != nil {
		return RenderSnapshot{}, err
	}
	b, _ := json.Marshal(d)
	var frozen Document
	if err := json.Unmarshal(b, &frozen); err != nil {
		return RenderSnapshot{}, err
	}
	out := RenderSnapshot{Document: frozen, Options: cloneRenderOptions(o)}
	fonts := map[string]bool{}
	fonts["Tomorrow"] = true
	fonts[frozen.Settings.CaptionFont] = true
	for _, c := range frozen.Captions {
		fonts[c.Style.Font] = true
	}
	for _, ov := range frozen.Overlays {
		fonts[ov.Font] = true
	}
	for _, seg := range frozen.Segments {
		var raw map[string]json.RawMessage
		if json.Unmarshal(seg.Legacy, &raw) == nil {
			var family string
			_ = json.Unmarshal(raw["font"], &family)
			fonts[family] = true
		}
	}
	families := make([]string, 0, len(fonts))
	for family := range fonts {
		families = append(families, family)
	}
	sort.Strings(families)
	for _, family := range families {
		if strings.TrimSpace(family) == "" {
			continue
		}
		face, found := typefaces.Lookup(family)
		if !found {
			return RenderSnapshot{}, fmt.Errorf("font %q is not installed", family)
		}

		paths := []string{face.Regular, face.Bold}
		if strings.EqualFold(face.Family, "Tomorrow") {
			bold, regular, err := ffmpegfonts.TitleFontPaths()
			if err != nil {
				return RenderSnapshot{}, err
			}
			if paths[0] == "" {
				paths[0] = regular
			}
			if paths[1] == "" {
				paths[1] = bold
			}
		}
		if paths[0] == "" && paths[1] == "" && strings.EqualFold(face.Family, "UnifrakturCook") {
			paths[1] = ffmpegfonts.TitleGothicPath()
		}
		captured := map[string]bool{}
		for _, path := range paths {
			if path == "" {
				continue
			}
			if !filepath.IsAbs(path) && face.Dir != "" {
				path = filepath.Join(face.Dir, path)
			}
			if captured[path] {
				continue
			}
			captured[path] = true
			data, err := os.ReadFile(path)
			if err != nil {
				return RenderSnapshot{}, fmt.Errorf("font %q: %w", family, err)
			}
			if len(data) > 20<<20 {
				return RenderSnapshot{}, fmt.Errorf("font %q exceeds 20MB", family)
			}
			sum := sha256.Sum256(data)
			out.Fonts = append(out.Fonts, FontReference{Family: face.Family, Hash: hex.EncodeToString(sum[:]), Path: path, Data: data})
		}
		if len(captured) == 0 {
			return RenderSnapshot{}, fmt.Errorf("font %q has no installed face", family)
		}
	}
	timeline, err := ProjectTimeline(frozen, nil)
	if err != nil {
		return RenderSnapshot{}, err
	}
	out.Timeline = timeline
	out.Document.Captions = make([]Caption, 0, len(timeline.Captions))
	for _, caption := range timeline.Captions {
		out.Document.Captions = append(out.Document.Captions, caption.Caption)
	}
	segmentsByID := make(map[string]Segment, len(frozen.Segments))
	for _, seg := range frozen.Segments {
		segmentsByID[seg.ID] = seg
	}
	for _, rs := range timeline.Segments {
		s := segmentsByID[rs.ID]
		if rs.Type == "gap" {
			s = Segment{ID: rs.ID, Type: rs.Type}
		}
		out.Resolved = append(out.Resolved, ResolvedRenderSegment{ID: rs.ID, Type: rs.Type, Text: s.Text, ClipID: rs.ClipID, VideoID: rs.VideoID, ExportJobID: s.ExportJobID, StartUS: rs.StartUS, DurationUS: rs.DurationUS, SourceInUS: rs.SourceInUS, Legacy: s.Legacy, Transition: s.Transition, Layout: cloneLayout(rs.Layout), Crops: clone(rs.Crops), Shots: clone(rs.Shots), ClipStartUS: s.ClipStartUS, GainDB: s.GainDB, GainDBSet: true, AudioSplit: s.AudioSplit, AudioInUS: s.AudioInUS, AudioOutUS: s.AudioOutUS})
	}
	return out, nil
}

// BuildRenderSnapshotWithAssets adds immutable project asset metadata to a snapshot.
func BuildRenderSnapshotWithAssets(ctx context.Context, tx pgx.Tx, owner, project pgtype.UUID, d Document, o RenderOptions, renderKind ...string) (RenderSnapshot, error) {
	runtimeDefault := censor.FromRuntime(ctx)
	resolvedCensor, resolveErr := ResolveProjectCensorSettings(d.Settings.Censor, o.Censor, &runtimeDefault)
	if resolveErr != nil {
		return RenderSnapshot{}, resolveErr
	}
	o.Censor = resolvedCensor
	s, err := BuildRenderSnapshot(d, o, renderKind...)
	if err != nil {
		return s, err
	}
	if o.Censor != nil && o.Censor.Enabled {
		sources, loadErr := loadTimelineSources(ctx, tx, s.Document)
		if loadErr != nil {
			return s, loadErr
		}
		// Match the editor's playback policy for self-hosted preview frames
		// and proxy samples. Exports still require full timing evidence.
		sources.LenientWordTiming = plugin.LiveIngest() == nil && len(renderKind) > 0 && renderKind[0] == "frame"
		s.Timeline, err = ProjectTimelineWithSources(s.Document, o.Censor, sources)
		if err != nil {
			return s, err
		}
	}
	if err := LoadOverlayClocks(ctx, db.New(tx), &s.Timeline, true); err != nil {
		return s, err
	}
	seen := map[string]bool{}
	for _, ov := range d.Overlays {
		if ov.AssetID == "" || seen[ov.AssetID] {
			continue
		}
		seen[ov.AssetID] = true
		var id pgtype.UUID
		var hash, path, mime string
		var w, h int
		var size int64
		if err = id.Scan(ov.AssetID); err != nil {
			return s, err
		}
		if err = func() error {
			v, err := sqlcQueries(tx).RenderSnapshotBuildRenderSnapshotWithAssetsArgs(ctx, id, project, owner)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&id, v.ID); err != nil {
				return err
			}
			if err = sqlcAssign(&hash, v.Hash); err != nil {
				return err
			}
			if err = sqlcAssign(&path, v.Path); err != nil {
				return err
			}
			if err = sqlcAssign(&mime, v.Mime); err != nil {
				return err
			}
			if err = sqlcAssign(&w, v.Width); err != nil {
				return err
			}
			if err = sqlcAssign(&h, v.Height); err != nil {
				return err
			}
			if err = sqlcAssign(&size, v.Size); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return s, err
		}
		raw, _ := json.Marshal(map[string]any{"id": id.String(), "hash": hash, "path": path, "mime": mime, "width": w, "height": h, "size": size})
		s.Assets = append(s.Assets, raw)
	}
	return s, nil
}

func loadTimelineSources(ctx context.Context, tx pgx.Tx, d Document) (TimelineSources, error) {
	q := db.New(tx)
	sources := TimelineSources{Cues: map[string][]censor.RichCue{}, Titles: map[string]string{}, Speechless: map[string]bool{}}
	for _, seg := range d.Segments {
		if seg.VideoID == "" || seg.Type == "gap" {
			continue
		}
		if _, ok := sources.Cues[seg.VideoID]; ok {
			continue
		}
		var id pgtype.UUID
		if err := id.Scan(seg.VideoID); err != nil {
			return TimelineSources{}, fmt.Errorf("timeline source video %s: %w", seg.VideoID, err)
		}
		video, err := q.GetVideoByID(ctx, id)
		if err != nil {
			return TimelineSources{}, fmt.Errorf("timeline source video %s title lookup: %w", seg.VideoID, err)
		}
		sources.Titles[seg.VideoID] = video.Title
		if video.ProbeData.Speechless() {
			sources.Speechless[seg.VideoID] = true
		}
		var raw []byte
		repaired, err := q.GetRepairedVideoTranscript(ctx, id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return TimelineSources{}, fmt.Errorf("timeline source video %s repaired transcript: %w", seg.VideoID, err)
		}
		if repaired != nil && len(repaired.Cues) > 0 {
			raw = repaired.Cues
		}
		if len(raw) == 0 {
			row, rowErr := q.GetVideoTranscript(ctx, id)
			if rowErr != nil && !errors.Is(rowErr, pgx.ErrNoRows) {
				return TimelineSources{}, fmt.Errorf("timeline source video %s transcript: %w", seg.VideoID, rowErr)
			}
			if row != nil {
				raw = row.Cues
			}
		}
		cues, err := censor.LoadRich(raw)
		if err != nil {
			return TimelineSources{}, fmt.Errorf("timeline source video %s transcript cues: %w", seg.VideoID, err)
		}
		sources.Cues[seg.VideoID] = cues
	}
	return sources, nil
}

// CompileRenderSnapshot converts frozen segments into renderer inputs, inserting explicit gaps.
func CompileRenderSnapshot(s RenderSnapshot) ([]map[string]any, error) {
	if len(s.Resolved) == 0 {
		return nil, fmt.Errorf("render snapshot has no segments")
	}
	var out []map[string]any
	var cursor int64
	for _, r := range s.Resolved {
		if r.StartUS > cursor {
			out = append(out, map[string]any{"type": "gap", "start_us": cursor, "duration_us": r.StartUS - cursor})
		}
		if r.DurationUS <= 0 {
			return nil, fmt.Errorf("segment %s has invalid duration", r.ID)
		}
		x := map[string]any{"id": r.ID, "type": r.Type, "text": r.Text, "clip_id": r.ClipID, "video_id": r.VideoID, "export_job_id": r.ExportJobID, "start_us": r.StartUS, "duration_us": r.DurationUS, "source_in_us": r.SourceInUS, "gain_db": r.GainDB, "gain_db_set": r.GainDBSet, "legacy": r.Legacy}
		if r.Transition != nil {
			x["transition"] = r.Transition
		}
		if r.Layout != nil {
			x["layout"] = r.Layout
		}
		if len(r.Crops) > 0 {
			x["crops"] = r.Crops
		}
		if len(r.Shots) > 0 {
			x["shots"] = r.Shots
		}
		if r.ClipStartUS != 0 {
			x["clip_start_us"] = r.ClipStartUS
		}
		if r.AudioSplit {
			x["audio_split"] = true
			x["audio_in_us"] = r.AudioInUS
			x["audio_out_us"] = r.AudioOutUS
		}
		out = append(out, x)
		if end := r.StartUS + r.DurationUS; end > cursor {
			cursor = end
		}
	}
	return out, nil
}
