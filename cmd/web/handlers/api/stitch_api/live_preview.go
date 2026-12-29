package stitch_api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/wordalign"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/audiobeds"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// LiveTimeline resolves the project's source-backed preview using the same
// cuts, caption times, and censor placements used by export.
// A flagged word with no stored time does not stop playback. That video is
// queued for alignment, and the bleeps that already have times stay in place.
func LiveTimeline(ctx context.Context, dbc *db.DatabaseConnection, owner, project pgtype.UUID, document stitch.Document) (timeline stitch.Timeline, err error) {
	ctx, end := observability.Start(ctx, "stitch.live_preview", attribute.Int("stitch.segments", len(document.Segments)))
	defer func() { end(err) }()
	runtimeDefault := censor.FromRuntime(ctx)
	optionsPtr, err := stitch.ResolveProjectCensorSettings(document.Settings.Censor, nil, &runtimeDefault)
	if err != nil {
		return stitch.Timeline{}, fmt.Errorf("project censor settings: %w", err)
	}
	var cuesByVideo map[string][]censor.RichCue
	titles := make(map[string]string)
	dimensions := make(map[string]stitch.SourceDimensions)
	speechless := make(map[string]bool)
	loaded := make(map[string]bool)
	for _, segment := range document.Segments {
		if segment.VideoID == "" || loaded[segment.VideoID] {
			continue
		}
		loaded[segment.VideoID] = true
		var videoID pgtype.UUID
		if err := videoID.Scan(segment.VideoID); err != nil {
			return stitch.Timeline{}, fmt.Errorf("preview source video %q has an invalid id: %w", segment.VideoID, err)
		}
		var title string
		var probe *videoinfo.ProbeInfo
		if err := func() error {
			v, err := sqlcQueries(dbc).LivePreviewLiveTimelineArgs(ctx, videoID)
			if err != nil {
				return err
			}
			if v == nil {
				return err
			}
			if err = sqlcAssign(&title, v.Title); err != nil {
				return err
			}
			if err = sqlcAssign(&probe, v.ProbeData); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return stitch.Timeline{}, fmt.Errorf("preview source video %s title and probe lookup: %w", segment.VideoID, err)
		}
		titles[segment.VideoID] = title
		if probe == nil {
			return stitch.Timeline{}, fmt.Errorf("preview source video %s %q has no usable probe dimensions", segment.VideoID, title)
		}
		if probe.Speechless() {
			speechless[segment.VideoID] = true
		}
		for _, stream := range probe.VideoStreams() {
			if stream.Width > 0 && stream.Height > 0 {
				dimensions[segment.VideoID] = stitch.SourceDimensions{Width: stream.Width, Height: stream.Height}
				break
			}
		}
		if dimensions[segment.VideoID].Width <= 0 {
			return stitch.Timeline{}, fmt.Errorf("preview source video %s %q has no usable probe dimensions", segment.VideoID, title)
		}
	}
	document.Captions = append([]stitch.Caption(nil), document.Captions...)
	timingPending := false
	if (optionsPtr != nil && optionsPtr.Enabled) || len(document.Captions) > 0 {
		cuesByVideo = make(map[string][]censor.RichCue)
		windows := previewSourceWindows(document)
		for _, segment := range document.Segments {
			if segment.VideoID == "" {
				continue
			}
			if _, loaded := cuesByVideo[segment.VideoID]; loaded {
				continue
			}
			var videoID pgtype.UUID
			err := videoID.Scan(segment.VideoID)
			if err != nil {
				return stitch.Timeline{}, fmt.Errorf("preview source video %q has an invalid id: %w", segment.VideoID, err)
			}
			q := dbc.Queries(ctx)
			tr, err := q.GetRepairedVideoTranscript(ctx, videoID)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && (tr == nil || previewCuesEmpty(tr.Cues))) {
				tr, err = q.GetVideoTranscript(ctx, videoID)
			}
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && tr == nil) {
				cuesByVideo[segment.VideoID] = nil
				continue
			}
			if err != nil {
				return stitch.Timeline{}, err
			}
			raw := tr.Cues
			_, endClip := observability.Start(ctx, "censor.clip", attribute.Int("censor.bytes", len(raw)))
			clipped, err := censor.ClipCueJSON(raw, windows[segment.VideoID])
			endClip(err)
			if err != nil {
				return stitch.Timeline{}, fmt.Errorf("preview source video %s transcript words: %w", segment.VideoID, err)
			}
			_, endLoad := observability.Start(ctx, "censor.load", attribute.Int("censor.bytes", len(clipped)))
			cues, err := censor.LoadRich(clipped)
			endLoad(err)
			if err != nil {
				return stitch.Timeline{}, fmt.Errorf("preview source video %s transcript words: %w", segment.VideoID, err)
			}
			video, err := q.GetVideoByID(ctx, videoID)
			if err != nil {
				return stitch.Timeline{}, err
			}
			if video != nil && video.VideoPath != nil {
				var opts censor.Options
				if optionsPtr != nil {
					opts = *optionsPtr
				}
				lang, _ := language.Tag(tr.Lang).Base()
				source := wordalign.OpenMeasurements(*video.VideoPath, lang.String())
				pending, err := stitch.ApplySourceTiming(ctx, &document, segment.VideoID, source, cues, opts, stitch.SourceCuts(document, segment.VideoID), false)
				if err != nil {
					return stitch.Timeline{}, err
				}
				timingPending = timingPending || pending
			}
			cuesByVideo[segment.VideoID] = cues
		}
	}
	_, endTimeline := observability.Start(ctx, "stitch.timeline", attribute.Int("stitch.segments", len(document.Segments)))
	timeline, err = stitch.ProjectTimelineWithSources(document, optionsPtr, stitch.TimelineSources{Cues: cuesByVideo, Titles: titles, Dimensions: dimensions, Speechless: speechless, LenientWordTiming: true})
	timeline.TimingPending = timingPending
	endTimeline(err)
	if err != nil {
		return stitch.Timeline{}, err
	}
	if err := stitch.LoadOverlayClocks(ctx, dbc.Queries(ctx), &timeline, false); err != nil {
		return stitch.Timeline{}, err
	}
	if optionsPtr != nil && optionsPtr.Enabled && optionsPtr.Mode == "clip" {
		bed, ok := audiobeds.Lookup(optionsPtr.Clip)
		if !ok {
			return stitch.Timeline{}, fmt.Errorf("preview censor sound %q is unavailable", optionsPtr.Clip)
		}
		timeline.CensorClipID = bed.ID
	}
	for _, segment := range timeline.Segments {
		if (segment.Type == "video" || segment.Type == "clip" || segment.Type == "stitch") && segment.SourceURL == "" {
			return stitch.Timeline{}, fmt.Errorf("live preview segment %s (%s) has no supported playable source", segment.ID, segment.Type)
		}
	}
	return timeline, nil
}

// previewCuePad keeps a cue that starts just before the cut, and a bleep that
// runs past the boundary word. Censor pad itself is at most half a second.
const previewCuePad = 2.0

func previewSourceWindows(document stitch.Document) map[string][][2]float64 {
	out := map[string][][2]float64{}
	for _, resolved := range stitch.Resolve(document) {
		seg := resolved.Segment
		if seg.VideoID == "" || seg.Type == "gap" || seg.Type == "title" {
			continue
		}
		start := float64(seg.SourceInUS) / 1e6
		span := float64(seg.DurationUS) / 1e6
		if seg.Speed > 0 && !seg.AudioSplit && seg.Layout == nil && len(seg.Shots) == 0 {
			span *= seg.Speed
		}
		end := start + span
		if seg.AudioSplit && seg.AudioOutUS > seg.AudioInUS {
			out[seg.VideoID] = append(out[seg.VideoID], [2]float64{float64(seg.AudioInUS)/1e6 - previewCuePad, float64(seg.AudioOutUS)/1e6 + previewCuePad})
		}
		if end < start {
			end = start
		}
		out[seg.VideoID] = append(out[seg.VideoID], [2]float64{start - previewCuePad, end + previewCuePad})
	}
	return out
}

func previewCuesEmpty(raw []byte) bool {
	switch strings.TrimSpace(string(raw)) {
	case "", "null", "[]":
		return true
	default:
		return false
	}
}
