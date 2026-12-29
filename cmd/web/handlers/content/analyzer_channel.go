package content

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

type analyzerChannelMembershipReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}
type analyzerChannelReader interface {
	GetChannel(context.Context, pgtype.UUID) (*db.Channel, error)
	GetChannelByIdentity(context.Context, *db.GetChannelByIdentityParams) (*db.Channel, error)
}

func lookupAnalyzerChannel(ctx context.Context, dbc *db.DatabaseConnection, overview *db.GetChannelOverviewRow) *db.Channel {
	if dbc == nil || dbc.Pool == nil || overview == nil {
		return nil
	}
	return resolveAnalyzerChannel(ctx, dbc.Pool, dbc.Queries(ctx), overview)
}

func resolveAnalyzerChannel(ctx context.Context, memberships analyzerChannelMembershipReader, channels analyzerChannelReader, overview *db.GetChannelOverviewRow) *db.Channel {
	if overview == nil {
		return nil
	}
	var count int
	var channelID pgtype.UUID
	if err := func() error {
		v, err := sqlcQueries(memberships).AnalyzerChannelMembershipArgs(ctx, overview.Uploader)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&count, v.Column1); err != nil {
			return err
		}
		if err = sqlcAssign(&channelID, v.Column2); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		slog.Error("analyzer channel membership lookup failed", "error", err, "uploader", overview.Uploader)
		return nil
	}
	if count > 1 {
		return nil
	}
	if count == 1 {
		channel, err := channels.GetChannel(ctx, channelID)
		if err != nil {
			slog.Error("analyzer stored channel lookup failed", "error", err, "channel_id", channelID)
		}
		return channel
	}
	return lookupChannelByURL(ctx, channels, overview)
}
