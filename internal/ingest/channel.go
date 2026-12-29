package ingest

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/channelid"
	"thirdcoast.systems/rewind/internal/channellinks"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/mediaformat"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

func attachChannel(ctx context.Context, q *db.Queries, video *db.Video, src string, info videoinfo.VideoInfo) {
	if video == nil {
		return
	}
	uploader := firstString(info.Channel, info.Uploader, video.Uploader)
	channelID := firstPointer(video.ChannelID, stringPointer(info.ChannelID))
	uploaderID := firstPointer(video.UploaderID, stringPointer(info.UploaderID))
	channelURL := firstString(derefStr(video.ChannelURL), info.ChannelURL)
	uploaderURL := firstString(derefStr(video.UploaderURL), info.UploaderURL)
	id := channelid.FromMetadata(src, uploader, channelID, uploaderID, channelURL, uploaderURL)
	dur := 0
	if video.DurationSeconds != nil {
		dur = int(*video.DurationSeconds)
	}
	format := mediaformat.Classify(src, dur, info.WasLive, info.LiveStatus)
	if strings.EqualFold(strings.TrimSpace(info.MediaType), mediaformat.Short) {
		format = mediaformat.Short
	}
	if !id.Groupable {
		// Keep source-only uploads, media URLs, and article pages out of the
		// channel identity table. In particular, do not clear or replace a
		// historical channel_row_id already attached to this video.
		if err := q.SetVideoFormatOnly(ctx, &db.SetVideoFormatOnlyParams{ID: video.ID, Format: format}); err != nil {
			slog.Warn("set video format failed", "video_id", video.ID, "error", err)
		}
		return
	}
	legacyID, lookupErr := q.FindLegacyOtherChannelByIdentity(ctx, &db.FindLegacyOtherChannelByIdentityParams{IdentityKey: id.Key, Platform: id.Platform})
	var channelRowID pgtype.UUID
	var err error
	if lookupErr == nil {
		updated, updateErr := q.UpdateLegacyOtherChannel(ctx, &db.UpdateLegacyOtherChannelParams{ID: legacyID, ChannelID: id.ChannelID, Uploader: id.Uploader, CanonicalURL: id.CanonicalURL})
		err = updateErr
		if err == nil {
			channelRowID = updated.ID
		}
	} else if errors.Is(lookupErr, pgx.ErrNoRows) {
		var ch *db.Channel
		ch, err = q.UpsertChannel(ctx, &db.UpsertChannelParams{
			Platform:     id.Platform,
			IdentityKey:  id.Key,
			ChannelID:    id.ChannelID,
			Uploader:     id.Uploader,
			CanonicalURL: id.CanonicalURL,
		})
		if err == nil {
			channelRowID = ch.ID
		}
	} else {
		err = lookupErr
	}
	if err != nil {
		slog.Warn("upsert channel failed", "video_id", video.ID, "error", err)
		return
	}
	if err := q.SetVideoChannelAndFormat(ctx, &db.SetVideoChannelAndFormatParams{
		ID:           video.ID,
		ChannelRowID: channelRowID,
		Format:       format,
	}); err != nil {
		slog.Warn("set video channel/format failed", "video_id", video.ID, "error", err)
	}
	if err := channellinks.HarvestVideo(ctx, q, channelRowID, video.ID, video.Title, video.Description); err != nil {
		slog.Warn("harvest channel links failed", "video_id", video.ID, "error", err)
	} else if err := q.MarkVideoLinksHarvested(ctx, video.ID); err != nil {
		slog.Warn("mark links harvested failed", "video_id", video.ID, "error", err)
	}
}

func runLinkHarvestUnit(ctx context.Context, dbc *db.DatabaseConnection) {
	select {
	case <-ctx.Done():
		return
	default:
	}
	q := dbc.Queries(ctx)
	if err := q.RelabelTwitterMentionsMisfiledAsYouTube(ctx); err != nil {
		slog.Warn("relabel twitter mentions failed", "error", err)
	}
	rows, err := q.ClaimVideosForLinkHarvest(ctx, 40)
	if err != nil {
		slog.Warn("link harvest claim failed", "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	slog.Info("link harvest unit", "videos", len(rows))
	for _, row := range rows {
		if row == nil || !row.ChannelRowID.Valid {
			continue
		}
		if err := channellinks.HarvestVideo(ctx, q, row.ChannelRowID, row.ID, row.Title, row.Description); err != nil {
			slog.Warn("link harvest failed", "video_id", row.ID, "error", err)
		}
	}
	if err := channellinks.ResolvePendingEdges(ctx, q); err != nil {
		slog.Warn("resolve channel edges failed", "error", err)
	}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func firstString(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func firstPointer(values ...*string) *string {
	for _, value := range values {
		if value != nil && strings.TrimSpace(*value) != "" {
			copy := strings.TrimSpace(*value)
			return &copy
		}
	}
	return nil
}

func stringPointer(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}
