// Package analyzer maintains channel-grain rollups for the channel analyzer.
// Tick refreshes one dirty channel per call. Wire it from rewind-ml
// runMLMaintenance; do not call it from an HTTP handler.
package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"thirdcoast.systems/rewind/internal/analyze"
	"thirdcoast.systems/rewind/internal/db"
)

// RollupQuerier is the pgx surface RefreshOne needs. *pgxpool.Pool satisfies it.
type RollupQuerier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Refresher rebuilds one channel_analyzer row from videos. Now overrides the
// clock used for the ISO week and for analyze.Analyze; nil means time.Now.
type Refresher struct {
	DB  RollupQuerier
	Now func() time.Time
}

// monthCounts is the uploads_by_month value for one YYYY-MM key.
// View, like, and length fields are lifetime totals of the videos uploaded
// that month. Rewind does not store views gained during the month.
type monthCounts struct {
	Video        int   `json:"video"`
	Livestream   int   `json:"livestream"`
	Short        int   `json:"short"`
	LongViews    int64 `json:"long_views"`
	ShortViews   int64 `json:"short_views"`
	LongLikes    int64 `json:"long_likes"`
	ShortLikes   int64 `json:"short_likes"`
	LongSeconds  int64 `json:"long_seconds"`
	ShortSeconds int64 `json:"short_seconds"`
	LongDurN     int   `json:"long_dur_n"`
	ShortDurN    int   `json:"short_dur_n"`
}

// Tick refreshes at most one dirty channel. runMLMaintenance should call this
// once per maintenance pass; cmd/ml/main.go is left for the join to wire.
func Tick(ctx context.Context, dbc *db.DatabaseConnection) error {
	if dbc == nil || dbc.Pool == nil {
		return nil
	}
	r := &Refresher{DB: dbc.Pool}
	_, err := r.RefreshOne(ctx)
	return err
}

// RefreshOne claims the oldest dirty channel and rebuilds its rollup.
// It refreshes at most one channel. A channel that is not dirty is left alone.
func (r *Refresher) RefreshOne(ctx context.Context) (bool, error) {
	if r == nil || r.DB == nil {
		return false, errors.New("analyzer: nil refresher")
	}
	var id pgtype.UUID
	err := func() error {
		v, err := sqlcQueries(r.DB).ClaimDirtyChannel(ctx)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&id, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !id.Valid) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return r.rebuild(ctx, id)
}

// RefreshChannel rebuilds one channel in this request. Analyze uses it so the
// creator page has numbers. Tick still claims a single dirty row.
func (r *Refresher) RefreshChannel(ctx context.Context, id pgtype.UUID) error {
	if r == nil || r.DB == nil {
		return errors.New("analyzer: nil refresher")
	}
	if !id.Valid {
		return nil
	}
	_, err := r.rebuild(ctx, id)
	return err
}

func (r *Refresher) rebuild(ctx context.Context, id pgtype.UUID) (bool, error) {
	rows, err := sqlcQueries(r.DB).ChannelVideosArgs(ctx, id)
	if err != nil {
		return r.rearm(ctx, id, err)
	}

	var (
		fileCount     int64
		catalogCount  int64
		coverageSum   float64
		availPublic   int64
		availUnlisted int64
		availMembers  int64
		availPrivate  int64
		availDeleted  int64
		availMissing  int64
		availUnknown  int64
		viewSum       int64
		likeSum       int64
		commentSum    int64
		videoCount    int64
	)
	months := map[string]monthCounts{}
	videos := make([]analyze.Video, 0)
	for _, sqlcRow := range rows {
		var (
			format       string
			media        string
			viewCount    *int64
			likeCount    *int64
			commentCount int64
			duration     *int32
			availability string
			coverage     float64
			uploaded     *time.Time
		)
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&format, sqlcRow.Format); err != nil {
				return err
			}
			if err := sqlcAssign(&media, sqlcRow.Media); err != nil {
				return err
			}
			if err := sqlcAssign(&viewCount, sqlcRow.ViewCount); err != nil {
				return err
			}
			if err := sqlcAssign(&likeCount, sqlcRow.LikeCount); err != nil {
				return err
			}
			if err := sqlcAssign(&commentCount, sqlcRow.CommentCount); err != nil {
				return err
			}
			if err := sqlcAssign(&duration, sqlcRow.DurationSeconds); err != nil {
				return err
			}
			if err := sqlcAssign(&availability, sqlcRow.Availability); err != nil {
				return err
			}
			if err := sqlcAssign(&coverage, sqlcRow.TranscriptCoverage); err != nil {
				return err
			}
			if err := sqlcAssign(&uploaded, sqlcRow.UploadDate); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return r.rearm(ctx, id, err)
		}
		videoCount++
		views := int64OrZero(viewCount)
		likes := int64OrZero(likeCount)
		viewSum += views
		likeSum += likes
		commentSum += commentCount
		coverageSum += coverage
		if media == "file" {
			fileCount++
		} else {
			catalogCount++
		}
		switch availability {
		case "public":
			availPublic++
		case "unlisted":
			availUnlisted++
		case "members_only":
			availMembers++
		case "private":
			availPrivate++
		case "deleted":
			availDeleted++
		case "missing":
			availMissing++
		default:
			availUnknown++
		}
		canon := canonicalFormat(format)
		dur := 0
		if duration != nil && *duration > 0 {
			dur = int(*duration)
		}
		var upload time.Time
		if uploaded != nil {
			upload = uploaded.UTC()
			key := upload.Format("2006-01")
			bucket := months[key]
			if canon == "short" {
				bucket.Short++
				bucket.ShortViews += views
				bucket.ShortLikes += likes
				if dur > 0 {
					bucket.ShortSeconds += int64(dur)
					bucket.ShortDurN++
				}
			} else {
				if canon == "livestream" {
					bucket.Livestream++
				} else {
					bucket.Video++
				}
				bucket.LongViews += views
				bucket.LongLikes += likes
				if dur > 0 {
					bucket.LongSeconds += int64(dur)
					bucket.LongDurN++
				}
			}
			months[key] = bucket
		}
		videos = append(videos, analyze.Video{
			Format:          canon,
			UploadDate:      upload,
			DurationSeconds: dur,
			ViewCount:       views,
			LikeCount:       likes,
			CommentCount:    commentCount,
		})
	}
	if err != nil {
		return r.rearm(ctx, id, err)
	}

	var transcriptCount, captionCount, localCount int64
	if err := func() error {
		v, err := sqlcQueries(r.DB).TranscriptCountArgs(ctx, id)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&transcriptCount, v.Column1); err != nil {
			return err
		}
		if err = sqlcAssign(&captionCount, v.Column2); err != nil {
			return err
		}
		if err = sqlcAssign(&localCount, v.Column3); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return r.rearm(ctx, id, err)
	}
	var chatCount int64
	if err := func() error {
		v, err := sqlcQueries(r.DB).ChatVideoCountArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&chatCount, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return r.rearm(ctx, id, err)
	}

	// coverage_n counts videos that have a transcript. Coverage may be 0 on
	// those rows, so a positive transcript_coverage is not the signal.
	// Non-transcript videos stay at the column default of 0, so summing every
	// scanned coverage matches the transcript rows.
	now := r.now()
	report := analyze.Analyze(videos, now)
	if report.Signals == nil {
		report.Signals = []analyze.Signal{}
	}
	autopsy, err := json.Marshal(storedAutopsy{
		Report: report,
		TranscriptSources: TranscriptSources{
			Captions: captionCount,
			Local:    localCount,
		},
	})
	if err != nil {
		return r.rearm(ctx, id, err)
	}
	uploads, err := json.Marshal(months)
	if err != nil {
		return r.rearm(ctx, id, err)
	}

	if err := sqlcQueries(r.DB).UpsertAnalyzerArgs(ctx, id, fileCount, catalogCount, transcriptCount, chatCount, coverageSum, transcriptCount, availPublic, availUnlisted, availMembers, availPrivate, availDeleted, availMissing, availUnknown, string(uploads), string(autopsy)); err != nil {
		return r.rearm(ctx, id, err)
	}

	week := pgtype.Date{Time: isoMonday(now), Valid: true}
	if err := sqlcQueries(r.DB).UpsertWeekArgs(ctx, id, week, videoCount, viewSum, likeSum, commentSum); err != nil {
		return r.rearm(ctx, id, err)
	}
	return true, nil
}

type storedAutopsy struct {
	analyze.Report
	TranscriptSources TranscriptSources `json:"transcript_sources"`
}

func (r *Refresher) rearm(ctx context.Context, id pgtype.UUID, cause error) (bool, error) {
	if r != nil && r.DB != nil && id.Valid {
		reason := ""
		if cause != nil {
			reason = cause.Error()
			if len(reason) > 240 {
				reason = reason[:240]
			}
		}
		payload, _ := json.Marshal(countJob{
			State:     CountFailed,
			Reason:    reason,
			StartedAt: r.now().UTC(),
			Done:      0,
			Total:     1,
		})
		_ = sqlcQueries(r.DB).RearmDirtyArgs(context.WithoutCancel(ctx), id, string(payload))
	}
	return false, cause
}

func (r *Refresher) now() time.Time {
	if r != nil && r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func int64OrZero(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func canonicalFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "livestream":
		return "livestream"
	case "short":
		return "short"
	default:
		return "video"
	}
}

// isoMonday is the UTC date of the ISO week (Monday) containing t.
func isoMonday(t time.Time) time.Time {
	t = t.UTC()
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	delta := (int(day.Weekday()) + 6) % 7
	return day.AddDate(0, 0, -delta)
}
