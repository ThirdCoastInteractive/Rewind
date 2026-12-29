package main

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/vision"
)

func visualMatchText(ctx context.Context, q *db.Queries, videoID pgtype.UUID, modelID string, ch mlcore.Chunk) (string, error) {
	query := visualQuery(ch)
	if query == "" || strings.TrimSpace(modelID) == "" {
		return "", nil
	}
	client := vision.FromEnv()
	if client.URL == "" {
		return "", nil
	}
	model, err := vision.ModelReady(ctx, q, client, vision.CLIPModel)
	if err != nil {
		return "", err
	}
	if model.Fingerprint != modelID {
		return "", nil
	}
	pred, err := client.Predict(ctx, query, nil)
	if err != nil {
		return "", err
	}
	vector, err := vision.Normalize(pred.CLIP)
	if err != nil {
		return "", err
	}
	rows, err := q.SearchVisualEmbeddings(ctx, &db.SearchVisualEmbeddingsParams{
		Embedding: vector, ModelID: modelID, VideoID: videoID, CandidateLimit: 30,
	})
	if err != nil {
		return "", err
	}
	picked := visualMatchHits(rows)
	if len(picked) == 0 || len(ch.Cues) == 0 {
		return "", nil
	}
	lo, hi := ch.Cues[0].Start, ch.Cues[len(ch.Cues)-1].End
	id := 1
	for _, p := range ch.Pictures {
		if p.ID+1 > id {
			id = p.ID + 1
		}
	}
	lines := make([]string, 0, len(picked))
	for _, row := range picked {
		lines = append(lines, mlcore.FormatMatchLine(id, row.SampleTs, row.Similarity, visualMatchOutside(row.SampleTs, lo, hi)))
		id++
	}
	return "Picture search (CLIP matches for this chunk's words; not a description of the image):\n" + strings.Join(lines, "\n"), nil
}

func visualQuery(ch mlcore.Chunk) string {
	var b strings.Builder
	for _, cue := range ch.Cues {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(strings.Join(strings.Fields(cue.Text), " "))
		if b.Len() >= 160 {
			break
		}
	}
	runes := []rune(strings.TrimSpace(b.String()))
	if len(runes) < 24 {
		return ""
	}
	if len(runes) > 160 {
		runes = runes[:160]
	}
	return string(runes)
}

func visualMatchHits(rows []*db.SearchVisualEmbeddingsRow) []*db.SearchVisualEmbeddingsRow {
	picked := make([]*db.SearchVisualEmbeddingsRow, 0, 3)
	for _, row := range rows {
		if row != nil && row.Similarity >= 0.28 {
			picked = append(picked, row)
			if len(picked) == 3 {
				return picked
			}
		}
	}
	if len(picked) == 0 && len(rows) > 0 && rows[0] != nil && rows[0].Similarity >= 0.24 {
		return []*db.SearchVisualEmbeddingsRow{rows[0]}
	}
	return picked
}

func visualMatchOutside(sample, lo, hi float64) bool {
	return sample < lo-5 || sample > hi+5
}
