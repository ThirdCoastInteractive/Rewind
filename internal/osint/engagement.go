package osint

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// ChannelEngagement is harvested comment activity on a channel, split into
// organic vs campaign/sock-suspect. Sock flags are observations, not proof.
type ChannelEngagement struct {
	Videos            int64   `json:"videos"`
	VideosCommented   int64   `json:"videos_commented"`
	ViewsCommented    int64   `json:"views_commented"`
	PlatformComments  int64   `json:"platform_comments"`
	HarvestedComments int64   `json:"harvested_comments"`
	OrganicComments   int64   `json:"organic_comments"`
	CampaignComments  int64   `json:"campaign_comments"`
	SockComments      int64   `json:"sock_comments"`
	UniqueCommenters  int64   `json:"unique_commenters"`
	UniqueOrganic     int64   `json:"unique_organic"`
	SockCommenters    int64   `json:"sock_commenters"`
	HarvestedPer1k    float64 `json:"harvested_per_1k_views"`
	OrganicPer1k      float64 `json:"organic_per_1k_views"`
	Inflation         float64 `json:"inflation"`
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Finalize fills per-1k rates and inflation from the raw counts.
func (e *ChannelEngagement) Finalize() {
	if e.ViewsCommented > 0 {
		e.HarvestedPer1k = float64(e.HarvestedComments) * 1000 / float64(e.ViewsCommented)
		e.OrganicPer1k = float64(e.OrganicComments) * 1000 / float64(e.ViewsCommented)
	}
	if e.HarvestedComments > 0 {
		e.Inflation = 1 - float64(e.OrganicComments)/float64(e.HarvestedComments)
		if e.Inflation < 0 {
			e.Inflation = 0
		}
	}
}

// Organic reports comments that are not in a detected campaign and not from an
// open sock_suggest flag. Campaign membership and sock flags can overlap.
func Organic(harvested, campaign, sockOverlapFree int64) int64 {
	n := harvested - campaign - sockOverlapFree
	if n < 0 {
		return 0
	}
	return n
}

// LoadChannelEngagement reads the rollup stored by refresh_channel_engagement.
// Comment ingest and OSINT maintenance keep that row current; the page does
// not scan video_comments.
func LoadChannelEngagement(ctx context.Context, q rowQuerier, uploader string, channelID pgtype.UUID) (ChannelEngagement, error) {
	var e ChannelEngagement
	if q == nil || (uploader == "" && !channelID.Valid) {
		return e, nil
	}
	if uploader == "" {
		err := func() error {
			v, err := sqlcQueries(q).EngagementLoadChannelEngagementArgs(ctx, channelID)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&uploader, v); err != nil {
				return err
			}
			return nil
		}()
		if errors.Is(err, pgx.ErrNoRows) {
			return e, nil
		}
		if err != nil {
			return e, err
		}
	}
	err := func() error {
		v, err := sqlcQueries(q).EngagementLoadChannelEngagement2Args(ctx, uploader)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&e.Videos, v.Videos); err != nil {
			return err
		}
		if err = sqlcAssign(&e.VideosCommented, v.VideosCommented); err != nil {
			return err
		}
		if err = sqlcAssign(&e.ViewsCommented, v.ViewsCommented); err != nil {
			return err
		}
		if err = sqlcAssign(&e.PlatformComments, v.PlatformComments); err != nil {
			return err
		}
		if err = sqlcAssign(&e.HarvestedComments, v.HarvestedComments); err != nil {
			return err
		}
		if err = sqlcAssign(&e.CampaignComments, v.CampaignComments); err != nil {
			return err
		}
		if err = sqlcAssign(&e.SockComments, v.SockComments); err != nil {
			return err
		}
		if err = sqlcAssign(&e.OrganicComments, v.OrganicComments); err != nil {
			return err
		}
		if err = sqlcAssign(&e.UniqueCommenters, v.UniqueCommenters); err != nil {
			return err
		}
		if err = sqlcAssign(&e.UniqueOrganic, v.UniqueOrganic); err != nil {
			return err
		}
		if err = sqlcAssign(&e.SockCommenters, v.SockCommenters); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return e, nil
	}
	if err != nil {
		return ChannelEngagement{}, err
	}
	e.Finalize()
	return e, nil
}
