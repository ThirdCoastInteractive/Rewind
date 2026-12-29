package textcls

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// Contract tables (created by migration 00087_osint_desk in another leaf):
//
// CREATE TABLE comment_scores (
//     comment_id UUID PRIMARY KEY REFERENCES video_comments(id) ON DELETE CASCADE,
//     model_digest TEXT NOT NULL DEFAULT '',
//     sentiment DOUBLE PRECISION,
//     toxicity DOUBLE PRECISION,
//     labels JSONB NOT NULL DEFAULT '{}'::jsonb,
//     simhash BIGINT,
//     scored_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
// );
//
// CREATE TABLE speech_scores (
//     id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
//     video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
//     set_id UUID REFERENCES context_window_sets(id) ON DELETE SET NULL,
//     start_ts DOUBLE PRECISION NOT NULL,
//     end_ts DOUBLE PRECISION NOT NULL,
//     model_digest TEXT NOT NULL DEFAULT '',
//     sentiment DOUBLE PRECISION,
//     toxicity DOUBLE PRECISION,
//     labels JSONB NOT NULL DEFAULT '{}'::jsonb,
//     scored_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
// );

// UnscoredComment is a video_comments row needing classification.
type UnscoredComment struct {
	ID   pgtype.UUID
	Text string
}

// SpeechWindow is a span of transcript/context text to score.
type SpeechWindow struct {
	SetID   pgtype.UUID
	StartTS float64
	EndTS   float64
	Text    string
}

// CommentBatchHashForVideo is sha256(max(updated_at)|count) for enqueue uniqueness.
func CommentBatchHashForVideo(ctx context.Context, pool *pgxpool.Pool, videoID pgtype.UUID) (string, error) {
	var maxUpdated *time.Time
	var count int64
	err := func() error {
		v, err := sqlcQueries(pool).StoreCommentBatchHashForVideoArgs(ctx, videoID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&maxUpdated, v.Max); err != nil {
			return err
		}
		if err = sqlcAssign(&count, v.Column2); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return "", err
	}
	if count == 0 {
		return "", pgx.ErrNoRows
	}
	stamp := ""
	if maxUpdated != nil {
		stamp = maxUpdated.UTC().Format(time.RFC3339Nano)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d", stamp, count)))
	return hex.EncodeToString(sum[:]), nil
}

// ListUnscoredCommentsForVideo returns comments missing a score for model_digest.
func ListUnscoredCommentsForVideo(ctx context.Context, pool *pgxpool.Pool, videoID pgtype.UUID, modelDigest string) ([]UnscoredComment, error) {
	rows, err := sqlcQueries(pool).StoreListUnscoredCommentsForVideoArgs(ctx, videoID, modelDigest)
	if err != nil {
		return nil, err
	}
	var out []UnscoredComment
	for _, sqlcRow := range rows {
		var row UnscoredComment
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&row.ID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&row.Text, sqlcRow.Text); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, err
}

// UpsertCommentScore writes one comment_scores row.
func UpsertCommentScore(ctx context.Context, pool *pgxpool.Pool, commentID pgtype.UUID, modelDigest string, sentiment, toxicity float64, labels []byte) error {
	if labels == nil {
		labels = []byte("{}")
	}
	err := sqlcQueries(pool).StoreUpsertCommentScoreArgs(ctx, commentID, modelDigest, sentiment, toxicity, labels)
	return err
}

// ListVideosNeedingCommentClassify finds videos with comments lacking current digest scores.
func ListVideosNeedingCommentClassify(ctx context.Context, pool *pgxpool.Pool, modelDigest string, limit int) ([]pgtype.UUID, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := sqlcQueries(pool).StoreListVideosNeedingCommentClassifyArgs(ctx, modelDigest, limit)
	if err != nil {
		return nil, err
	}
	var out []pgtype.UUID
	for _, sqlcRow := range rows {
		var id pgtype.UUID
		if err = sqlcAssign(&id, sqlcRow); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, err
}

// ListContextWindowsForSpeechTone prefers succeeded context windows; caller falls back to cues.
func ListContextWindowsForSpeechTone(ctx context.Context, pool *pgxpool.Pool, videoID pgtype.UUID) ([]SpeechWindow, error) {
	rows, err := sqlcQueries(pool).StoreListContextWindowsForSpeechToneArgs(ctx, videoID)
	if err != nil {
		return nil, err
	}
	var out []SpeechWindow
	for _, sqlcRow := range rows {
		var w SpeechWindow
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&w.SetID, sqlcRow.SetID); err != nil {
				return err
			}
			if err := sqlcAssign(&w.StartTS, sqlcRow.StartTs); err != nil {
				return err
			}
			if err := sqlcAssign(&w.EndTS, sqlcRow.EndTs); err != nil {
				return err
			}
			if err := sqlcAssign(&w.Text, sqlcRow.Btrim); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, err
}

// UpsertSpeechScore inserts or refreshes a speech span score.
func UpsertSpeechScore(ctx context.Context, pool *pgxpool.Pool, videoID, setID pgtype.UUID, startTS, endTS float64, modelDigest string, sentiment, toxicity float64, labels []byte) error {
	if labels == nil {
		labels = []byte("{}")
	}
	var set any
	if setID.Valid {
		set = setID
	}
	err := sqlcQueries(pool).StoreUpsertSpeechScoreArgs(ctx, videoID, set, startTS, endTS, modelDigest, sentiment, toxicity, labels)
	return err
}

// ListVideosNeedingSpeechTone finds videos with transcripts but no speech_scores for digest.
func ListVideosNeedingSpeechTone(ctx context.Context, pool *pgxpool.Pool, modelDigest string, limit int) ([]pgtype.UUID, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := sqlcQueries(pool).StoreListVideosNeedingSpeechToneArgs(ctx, modelDigest, limit)
	if err != nil {
		return nil, err
	}
	var out []pgtype.UUID
	for _, sqlcRow := range rows {
		var id pgtype.UUID
		if err = sqlcAssign(&id, sqlcRow); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, err
}

// LabelsJSON marshals classifier label maps.
func LabelsJSON(labels map[string]any) []byte {
	if labels == nil {
		return []byte("{}")
	}
	raw, err := json.Marshal(labels)
	if err != nil {
		return []byte("{}")
	}
	return raw
}
