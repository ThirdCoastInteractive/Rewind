package voicematch

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgtype"
	"math"
	"slices"
	"sort"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

// RegionVersion can be re-run without changing enrollment or track-level matches.
const RegionVersion = "voice-match-v8-regions"

type RegionReference struct {
	Profile string    `json:"profile"`
	Vector  []float64 `json:"vector"`
}
type Region struct {
	Unassigned   [][]analysistimeline.SeparatedWord `json:"unassigned,omitempty"`
	Anonymous    bool                               `json:"anonymous,omitempty"`
	Partial      bool                               `json:"partial,omitempty"`
	Inferred     bool                               `json:"inferred,omitempty"`
	Corroborated bool                               `json:"corroborated,omitempty"`
	Profile      string                             `json:"profile"`
	Start        float64                            `json:"start"`
	End          float64                            `json:"end"`
	Score        float64                            `json:"score"`
	Margin       float64                            `json:"margin"`
	Labels       []string                           `json:"labels"`
	Words        []analysistimeline.SeparatedWord   `json:"words,omitempty"`
}

func RegionGallery(ctx context.Context, q *db.Queries, videoID pgtype.UUID, model string) ([]RegionReference, error) {
	rows, err := q.ListVoiceReferenceEmbeddings(ctx, &db.ListVoiceReferenceEmbeddingsParams{VideoID: videoID, ModelFingerprint: model})
	if err != nil {
		return nil, err
	}
	var gallery []galleryEmbedding
	for _, row := range rows {
		seed := galleryEmbedding{profileID: row.ProfileID, recording: row.RecordingKey, curated: row.Curated, sampleCount: int(row.SampleCount), speechSeconds: row.SpeechSeconds}
		if json.Unmarshal(row.VectorJson, &seed.vector) == nil && usableReference(seed) {
			gallery = append(gallery, seed)
		}
	}
	var out []RegionReference
	distinct := map[string]bool{}
	for _, seed := range preferCurated(gallery) {
		key := seed.profileID.String()
		distinct[key] = true
		out = append(out, RegionReference{key, seed.vector})
	}
	if len(distinct) < 2 {
		return nil, nil
	}
	return out, nil
}

// PublishRegions runs under the same source, turn and job lease locks as Process.
// Each group must cover its original tracks and explicitly mark partial reads.
// Anonymous readings are stored independently and cannot supply a name.
func PublishRegions(ctx context.Context, q *db.Queries, in PublishInput, turns []analysistimeline.Turn, refs []RegionReference, regions []Region) error {
	current, err := RegionGallery(ctx, q, in.VideoID, in.ModelFingerprint)
	if err != nil {
		return err
	}
	if len(current) != len(refs) {
		return ErrStale
	}
	ids := map[string]pgtype.UUID{}
	for i, r := range current {
		if r.Profile != refs[i].Profile || !slices.Equal(r.Vector, refs[i].Vector) {
			return ErrStale
		}
		var id pgtype.UUID
		if err := id.Scan(r.Profile); err != nil {
			return err
		}
		ids[r.Profile] = id
	}
	if !validRegions(turns, regions, ids) {
		return ErrInvalidInput
	}
	groups := map[string][]Region{}
	anonymous := []Region{}
	for _, r := range regions {
		if r.Anonymous {
			anonymous = append(anonymous, r)
			continue
		}
		for i, words := range r.Unassigned {
			if len(words) > 0 {
				anonymous = append(anonymous, Region{Anonymous: true, Profile: []string{"stream_1", "stream_2"}[i], Start: r.Start, End: r.End, Labels: r.Labels, Words: words})
			}
		}
		r.Unassigned = nil
		groups[r.Profile] = append(groups[r.Profile], r)
	}
	reads, err := json.Marshal(anonymous)
	if err != nil {
		return err
	}
	if err = q.SaveOverlapReadings(ctx, &db.SaveOverlapReadingsParams{VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Readings: reads}); err != nil {
		return err
	}
	if err = q.ClearVoiceRegions(ctx, in.VideoID); err != nil {
		return err
	}
	for k, rs := range groups {
		raw, err := json.Marshal(rs)
		if err != nil {
			return err
		}
		if err = q.InsertVoiceRegions(ctx, &db.InsertVoiceRegionsParams{VideoID: in.VideoID, ProfileID: ids[k], SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, ModelFingerprint: in.ModelFingerprint, Regions: raw}); err != nil {
			return err
		}
	}
	return nil
}

func totalSpeech(ts []analysistimeline.Turn) float64 {
	var seconds float64
	for _, t := range ts {
		seconds += t.End - t.Start
	}
	return seconds
}

func validRegions(turns []analysistimeline.Turn, rs []Region, ids map[string]pgtype.UUID) bool {
	if len(rs) > 4096+3*(2*len(turns)+1)+3*int(totalSpeech(turns)/8) {
		return false
	}
	byLabel := map[string][]analysistimeline.Turn{}
	pooled := map[string]bool{}
	for _, t := range turns {
		byLabel[t.Speaker] = append(byLabel[t.Speaker], t)
		pooled[t.Speaker] = pooled[t.Speaker] || t.Pooled
	}
	for _, ts := range byLabel {
		sort.Slice(ts, func(i, j int) bool { return ts[i].Start < ts[j].Start })
	}
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].Start < rs[j].Start })
	var last float64
	for len(rs) > 0 {
		r := rs[0]
		size := len(r.Labels)
		if size < 1 || size > 3 || len(rs) < size || r.Start < last || !analysistimeline.UsableInterval(r.Start, r.End) || r.End-r.Start > 8.001 {
			return false
		}
		voiced := 0
		seen := map[string]bool{}
		for partIndex, part := range rs[:size] {
			if part.Start != r.Start || part.End != r.End || !slices.Equal(part.Labels, r.Labels) || part.Partial != r.Partial || part.Anonymous != r.Anonymous || seen[part.Profile] || len(part.Words) > 128 {
				return false
			}
			if len(part.Unassigned) > 0 {
				if partIndex != 0 || size != 2 || len(part.Unassigned) != 2 || len(r.Words)+len(rs[1].Words) != 0 {
					return false
				}
				for _, stream := range part.Unassigned {
					if len(stream) > 128 {
						return false
					}
					for _, w := range stream {
						if math.IsNaN(w.At) || w.At < r.Start || w.At >= r.End || w.Text == "" || len(w.Text) > 256 {
							return false
						}
					}
				}
			}
			seen[part.Profile] = true
			if part.Anonymous {
				if size != 3 || (part.Profile != "stream_1" && part.Profile != "stream_2" && part.Profile != "stream_3") {
					return false
				}
			} else if !ids[part.Profile].Valid || math.IsNaN(part.Score) || math.IsNaN(part.Margin) || part.Score > 1 || part.Margin > 2 || part.Score < .80 || part.Margin < .02 {
				return false
			}
			if len(part.Words) > 0 {
				voiced++
			}
			for _, w := range part.Words {
				if math.IsNaN(w.At) || w.At < r.Start || w.At >= r.End || w.Text == "" || len(w.Text) > 256 {
					return false
				}
			}
		}
		if r.Partial != (voiced > 0 && voiced < size) || (r.Anonymous && voiced == 0) {
			return false
		}
		if size == 1 && (r.End-r.Start < 1.999 || r.Score < .85 || r.Margin < .08 || voiced != 0) {
			return false
		}
		for i, label := range r.Labels {
			if i > 0 && r.Labels[i-1] >= label {
				return false
			}
			ts := byLabel[label]
			j := sort.Search(len(ts), func(i int) bool { return ts[i].Start > r.Start+.001 })
			if pooled[label] || j == 0 {
				return false
			}
			end := ts[j-1].End
			for ; j < len(ts) && ts[j].Start <= end+.001 && end < r.End; j++ {
				end = max(end, ts[j].End)
			}
			if end+.001 < r.End {
				return false
			}
		}
		rs = rs[size:]
		last = r.End
	}
	return true
}
