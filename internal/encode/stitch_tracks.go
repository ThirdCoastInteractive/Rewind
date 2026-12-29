package encode

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func resolveMixLanes(ctx context.Context, q *db.Queries, downloadsDir string, doc stitch.Document, probeHasAudio func(string) (bool, error)) ([]ffmpeg.MixLane, []func(), error) {
	var lanes []ffmpeg.MixLane
	var cleanups []func()
	for i, track := range doc.Tracks {
		heard := stitch.TrackHeard(doc.Tracks, i)
		shown := stitch.TrackShown(doc.Tracks, i)
		if !heard && !shown {
			continue
		}
		for _, clip := range track.Clips {
			path, cleanup, err := resolveTrackMedia(ctx, q, downloadsDir, clip.VideoID)
			if cleanup != nil {
				cleanups = append(cleanups, cleanup)
			}
			if err != nil {
				return nil, cleanups, err
			}
			hasAudio := false
			if heard {
				var probeErr error
				hasAudio, probeErr = probeHasAudio(path)
				if probeErr != nil {
					return nil, cleanups, fmt.Errorf("probe track clip %s: %w", clip.ID, probeErr)
				}
				if track.Kind == stitch.TrackAudio && !hasAudio {
					return nil, cleanups, fmt.Errorf("audio track clip %s has no audio stream", clip.ID)
				}
			}
			lane := ffmpeg.MixLane{
				Input:        path,
				SourceIn:     time.Duration(clip.SourceInUS) * time.Microsecond,
				Duration:     time.Duration(clip.DurationUS) * time.Microsecond,
				At:           time.Duration(clip.StartUS) * time.Microsecond,
				HasVideo:     shown,
				HasAudio:     heard && hasAudio,
				AudioFilters: stitch.AudioFilterChain(clip, track.GainDB, doc.Settings.AudioGain),
				X:            clip.X,
				Y:            clip.Y,
				Width:        clip.Width,
				Height:       clip.Height,
				Opacity:      clip.ShownOpacity(),
				FullFrame:    clip.Width == 0 && clip.Height == 0,
				Duck:         mixDuck(track, heard),
			}
			if !lane.HasVideo && !lane.HasAudio {
				continue
			}
			lanes = append(lanes, lane)
		}
	}
	return lanes, cleanups, nil
}

// TrackSourceFile resolves one stitch video to a local media path.
func TrackSourceFile(ctx context.Context, q *db.Queries, downloadsDir, videoID string) (string, func(), error) {
	return resolveTrackMedia(ctx, q, downloadsDir, videoID)
}

func mixDuck(track stitch.Track, heard bool) *ffmpeg.MixDuck {
	if !heard || track.Duck == nil {
		return nil
	}
	resolved := stitch.ResolvedTrackDuck(*track.Duck)
	return &ffmpeg.MixDuck{
		Threshold: math.Pow(10, resolved.ThresholdDB/20),
		Ratio:     math.Pow(10, resolved.DepthDB/20),
		AttackMS:  resolved.AttackMS,
		ReleaseMS: resolved.ReleaseMS,
	}
}

func scaleMixLanes(lanes []ffmpeg.MixLane, fromW, fromH, toW, toH int) {
	if fromW <= 0 || fromH <= 0 || toW <= 0 || toH <= 0 {
		return
	}
	sx := float64(toW) / float64(fromW)
	sy := float64(toH) / float64(fromH)
	if math.Abs(sx-1) < 1e-6 && math.Abs(sy-1) < 1e-6 {
		return
	}
	for i := range lanes {
		lanes[i].X *= sx
		lanes[i].Y *= sy
		lanes[i].Width *= sx
		lanes[i].Height *= sy
	}
}

func resolveTrackMedia(ctx context.Context, q *db.Queries, downloadsDir, videoID string) (string, func(), error) {
	var videoUUID pgtype.UUID
	if err := videoUUID.Scan(videoID); err != nil {
		return "", nil, fmt.Errorf("invalid video_id %q: %w", videoID, err)
	}
	videoRow, err := q.GetVideoByID(ctx, videoUUID)
	if err != nil {
		return "", nil, fmt.Errorf("video %q not found: %w", videoID, err)
	}
	if videoRow.TenantID.Valid && videoRow.TenantID.Bytes != [16]byte{} {
		if incoming, scoped := plugin.TenantScope(ctx); scoped && incoming != videoRow.TenantID.String() {
			return "", nil, fmt.Errorf("stitch video tenant scope mismatch")
		}
		ctx = plugin.WithTenantScope(ctx, videoRow.TenantID.String(), true)
	} else if plugin.LiveIngest() != nil {
		return "", nil, fmt.Errorf("live stitch video %q has no workspace tenant", videoID)
	}
	var videoPath string
	if videoRow.VideoPath != nil {
		videoPath = *videoRow.VideoPath
	}
	inputPath, cleanup, sourceErr := recordingSource(ctx, videoID, videoPath)
	if sourceErr != nil {
		return "", cleanup, fmt.Errorf("resolve recording for video %q: %w", videoID, sourceErr)
	}
	if inputPath == "" {
		nextPath, nextCleanup, _ := plugin.MasterSource(ctx, videoID)
		if nextPath != "" {
			inputPath = nextPath
		}
		if nextCleanup != nil {
			if cleanup != nil {
				previous := cleanup
				cleanup = func() {
					previous()
					nextCleanup()
				}
			} else {
				cleanup = nextCleanup
			}
		}
	}
	if inputPath == "" {
		inputPath = findVideoFile(filepath.Join(downloadsDir, videoID), videoID)
	}
	if inputPath == "" {
		return "", cleanup, fmt.Errorf("video file not found for video %q", videoID)
	}
	return inputPath, cleanup, nil
}
