package diarize

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	LivePrompt  = "nemotron3-live-v1"
	LiveSeconds = 150
	LiveOverlap = 15
)

// The DVR basename includes the recording and download job. Size and
// modification time change with every append and cannot identify a live job.
func LiveFingerprint(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte("rewind-live-audio-v1\n"+filepath.Base(path))))
}

// LiveState is committed together with the merged turns. Recording coverage
// separately from speech also checkpoints silent windows. Centroids are scoped
// to this one capture and never become named or cross-recording identities.
type LiveState struct {
	Archive    string               `json:"archive,omitempty"`
	Source     string               `json:"source"`
	Coverage   [][2]float64         `json:"coverage"`
	VoiceModel string               `json:"voice_model,omitempty"`
	Centroids  map[string][]float64 `json:"centroids,omitempty"`
}

// BindFinal is called in the transaction that replaces the verified DVR
// with its completed archive. Other imports must never adopt this coverage.
func BindFinal(ctx context.Context, q *db.Queries, id pgtype.UUID, preview, path string) error {
	state, err := LoadLive(ctx, q, id)
	if err != nil || state.Source == "" || state.Source != LiveFingerprint(preview) {
		return err
	}
	state.Archive, err = audioevents.FingerprintFile(path)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return q.UpsertLiveSpeakerState(ctx, &db.UpsertLiveSpeakerStateParams{VideoID: id, State: raw})
}

func LoadLive(ctx context.Context, q *db.Queries, id pgtype.UUID) (LiveState, error) {
	raw, err := q.GetLiveSpeakerState(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return LiveState{}, nil
	}
	if err != nil {
		return LiveState{}, err
	}
	var state LiveState
	err = json.Unmarshal(raw, &state)
	return state, err
}

func LiveCoverage(ctx context.Context, q *db.Queries, id pgtype.UUID) ([][2]float64, error) {
	state, err := LoadLive(ctx, q, id)
	if err != nil || state.Source == "" {
		return nil, err
	}
	video, err := q.GetVideoByID(ctx, id)
	if err != nil || video == nil || !video.IngestOpen || video.VideoPath == nil || state.Source != LiveFingerprint(*video.VideoPath) {
		return nil, err
	}
	return state.Coverage, nil
}

// Next gives the newest complete window first claim. Older gaps fill
// backwards so a recent five-minute context has both halves quickly.
func (s LiveState) Next(through float64) (float64, float64, bool) {
	if !finite(through) {
		return 0, 0, false
	}
	end := math.Floor(through/LiveSeconds) * LiveSeconds
	for i := len(s.Coverage) - 1; i >= 0; i-- {
		r := s.Coverage[i]
		if r[0] < end && r[1] >= end {
			end = r[0]
		}
	}
	if end < LiveSeconds {
		return 0, 0, false
	}
	return end - LiveSeconds, end, true
}

func (s *LiveState) mark(start, end float64) {
	ranges := append(s.Coverage, [2]float64{start, end})
	sort.Slice(ranges, func(i, j int) bool { return ranges[i][0] < ranges[j][0] })
	out := ranges[:0]
	for _, r := range ranges {
		i := len(out) - 1
		if i >= 0 && out[i][1] >= r[0] {
			out[i][1] = max(out[i][1], r[1])
		} else {
			out = append(out, r)
		}
	}
	s.Coverage = out
}

func LiveInput(source string, start, end float64) string {
	return fmt.Sprintf("%s:%.0f:%.0f", source, start, end)
}

// EnqueueLive never probes audio or waits on a model. The active-audio
// unique index keeps the work bounded to one queued or running claim.
func EnqueueLive(ctx context.Context, q *db.Queries, id pgtype.UUID, path string, through float64) error {
	if !Enabled(ctx) || runtimecfg.Bool(ctx, "ml.paused") || q == nil || !id.Valid || path == "" || through < LiveSeconds {
		return nil
	}
	state, err := LoadLive(ctx, q, id)
	if err != nil {
		return err
	}
	source := LiveFingerprint(path)
	if state.Source != source {
		state = LiveState{Source: source}
	}
	start, end, ok := state.Next(through)
	if !ok {
		return nil
	}
	priority := int32(35)
	if end > through-2*LiveSeconds {
		priority = 12
	}
	return plugin.Enqueue(ctx, plugin.Job{
		Kind: plugin.KindDiarize, VideoID: uuid.UUID(id.Bytes).String(), ModelDigest: ModelNemotron3,
		PromptVersion: LivePrompt, InputHash: LiveInput(source, start, end), Priority: priority,
	})
}
