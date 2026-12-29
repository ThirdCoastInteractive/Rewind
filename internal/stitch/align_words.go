package stitch

import (
	"context"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
)

// AlignVideoWordGaps timestamps existing cue text for one source video.
// end <= start selects the whole transcript. Cue text is kept. A cue whose
// flagged words are already timed is left alone. jobID, when valid, stores
// the previous transcript in the same transaction as the word update.
// The returned count is the number of cues sent to alignment.
func (s *Store) AlignVideoWordGaps(ctx context.Context, videoID, jobID pgtype.UUID, start, end float64, options censor.Options) (int, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("alignment needs a video")
	}
	return wordalign.AlignVideoWordGaps(ctx, s.db, videoID, jobID, start, end, options)
}

// AlignmentRanges lists the source audio windows a stitch document plays.
func AlignmentRanges(doc Document) map[string][][2]float64 {
	out := map[string][][2]float64{}
	for _, cut := range resolvedCensorCuts(doc) {
		a, b := cut.SourceRead()
		if b <= a || cut.VideoID == "" {
			continue
		}
		out[cut.VideoID] = append(out[cut.VideoID], [2]float64{a, b})
	}
	for video, spans := range out {
		out[video] = mergeAlignRanges(spans)
	}
	return out
}

func mergeAlignRanges(in [][2]float64) [][2]float64 {
	if len(in) == 0 {
		return nil
	}
	sort.Slice(in, func(i, j int) bool { return in[i][0] < in[j][0] })
	out := [][2]float64{in[0]}
	for _, span := range in[1:] {
		last := &out[len(out)-1]
		if span[0] <= last[1]+1 {
			if span[1] > last[1] {
				last[1] = span[1]
			}
			continue
		}
		out = append(out, span)
	}
	return out
}

func sameCueText(before, after []byte) error {
	return wordalign.SameText(before, after)
}
