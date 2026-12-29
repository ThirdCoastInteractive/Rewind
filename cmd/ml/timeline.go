package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"strings"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/captions"
)

func loadAnalysisTimeline(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (*analysistimeline.Timeline, error) {
	return LoadAnalysisTimeline(ctx, q, videoID)
}
func LoadAnalysisTimeline(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (*analysistimeline.Timeline, error) {
	tl := &analysistimeline.Timeline{Cues: []analysistimeline.Cue{}, Turns: []analysistimeline.Turn{}, Events: []analysistimeline.Event{}}
	tr, err := q.GetVideoTranscript(ctx, videoID)
	var sourceCues []captions.Cue
	transcriptHash := "missing"
	if err == nil && tr != nil {
		transcriptHash, _ = q.GetTranscriptFingerprint(ctx, videoID)
		cs, e := captions.CuesFromStoredTranscript(tr.Cues, tr.Raw)
		if e != nil {
			return nil, e
		}
		sourceCues = cs
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	v, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		return nil, err
	}
	mediaFP := mediaSourceFingerprint(ctx, v)
	turnSource, turnHash := "missing", ""
	if row, e := q.GetSpeakerTurns(ctx, videoID); e == nil && row != nil {
		turnSource = row.Source + ":" + row.Model + ":" + row.Fingerprint
		turnHash = row.TurnHash
		if row.SourceFingerprint == mediaFP {
			var ts []diarize.Turn
			if e = json.Unmarshal(row.Turns, &ts); e == nil {
				for _, t := range ts {
					tl.Turns = append(tl.Turns, analysistimeline.Turn{Start: t.Start, End: t.End, Speaker: t.Speaker, Pooled: t.Pooled})
				}
			}
		} else {
			turnSource = "stale:" + row.Source
		}
	} else if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return nil, e
	}
	if len(tl.Turns) > 0 {
		s, err := speakeridentity.LoadForTranscript(ctx, q, videoID)
		if err != nil {
			return nil, err
		}
		if s.SourceFingerprint == mediaFP && s.TurnHash == turnHash {
			tl.Turns = s.Turns
		}
	}
	index := analysistimeline.NewSpeakerIndex(tl.Turns)
	for _, c := range sourceCues {
		c.Text = strings.TrimSpace(c.Text)
		if c.Text == "" || !analysistimeline.UsableInterval(c.Start, c.End) {
			continue
		}
		attributed := index.Attribute(c)
		attributed.ID = len(tl.Cues) + 1
		tl.Cues = append(tl.Cues, attributed)
	}
	setID, eventDigest := "missing", ""
	if set, e := q.GetLatestAudioEventSet(ctx, videoID); e == nil && set != nil {
		setID = set.ID.String()
		eventDigest = set.ModelDigest + ":" + set.ConfigHash
		if set.Status == "succeeded" && set.SourceFingerprint == mediaFP {
			rows, e := q.ListMediaEventsForSet(ctx, set.ID)
			if e != nil {
				return nil, e
			}
			for _, x := range rows {
				tl.Events = append(tl.Events, analysistimeline.Event{Start: x.StartTs, End: x.EndTs, Kind: x.Kind, ScorePeak: float64(x.ScorePeak), ScoreMean: float64(x.ScoreMean)})
			}
		} else {
			setID += ":" + set.Status + ":stale"
		}
	} else if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return nil, e
	}
	visualSource, visualSetID, visualModel := "missing", "", ""
	if set, e := q.GetActiveVisualIndexSet(ctx, videoID); e == nil && set != nil {
		visualSetID = set.ID.String()
		if visualAssetMatches(v, set.AssetFingerprint) {
			visualSource = "present"
			visualModel = set.ModelID
			rows, e := q.ListVisualSampleDistances(ctx, set.ID)
			if e != nil {
				return nil, e
			}
			tl.Pictures = picturesFromDistances(rows)
		} else {
			visualSource = "stale:" + visualSetID
		}
	} else if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return nil, e
	}
	tl.VisualSource = visualSource
	tl.VisualModel = visualModel
	if err := analysistimeline.Validate(tl); err != nil {
		return nil, err
	}
	tl.Fingerprint = analysistimeline.CanonicalFingerprint(transcriptHash, mediaFP, turnSource, turnHash, setID, eventDigest, tl.Cues, tl.Turns, tl.Events, visualSource, visualSetID, visualModel, tl.Pictures)
	return tl, nil
}

func picturesFromDistances(rows []*db.ListVisualSampleDistancesRow) []analysistimeline.Picture {
	if len(rows) == 0 {
		return nil
	}
	gap := 5.0
	if len(rows) >= 2 && rows[1].SampleTs > rows[0].SampleTs {
		gap = rows[1].SampleTs - rows[0].SampleTs
	}
	times := make([]float64, 0, len(rows)+1)
	dists := make([]float64, 0, len(rows)+1)
	first := rows[0].SampleTs - gap
	if first < 0 {
		first = 0
	}
	times = append(times, first)
	dists = append(dists, -1)
	for _, row := range rows {
		times = append(times, row.SampleTs)
		dists = append(dists, row.Distance)
	}
	return analysistimeline.PictureChanges(times, dists)
}

func visualAssetMatches(v *db.Video, stored string) bool {
	if v == nil || !v.ID.Valid || strings.TrimSpace(stored) == "" {
		return false
	}
	path := ""
	if v.VideoPath != nil {
		path = *v.VideoPath
	}
	dur := 0.0
	if v.DurationSeconds != nil {
		dur = float64(*v.DurationSeconds)
	}
	asset, err := frames.Resolve(uuidString(v.ID), path, dur)
	if err != nil {
		return false
	}
	return frames.Describes(asset, stored)
}
func mediaSourceFingerprint(ctx context.Context, v *db.Video) string {
	if v == nil {
		return "missing"
	}
	path, cleanup := resolveVideoPath(ctx, v, envOr("DOWNLOADS_DIR", "/downloads"))
	if cleanup != nil {
		defer cleanup()
	}
	if path != "" {
		if fp, e := audioevents.FingerprintFile(path); e == nil {
			return fp
		}
	}
	if v.FileHash != nil && strings.TrimSpace(*v.FileHash) != "" {
		return "db-sha256:" + strings.TrimSpace(*v.FileHash)
	}
	return "source:" + strings.TrimSpace(v.Src)
}
