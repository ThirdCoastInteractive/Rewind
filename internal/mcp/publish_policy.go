package mcp

import (
	"context"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/youtube"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func validatePublishPolicy(ctx context.Context, dbc *db.DatabaseConnection, store *stitch.Store, owner pgtype.UUID, job stitch.RenderJob, in youtubePublishInput) error {
	return youtube.ValidateStitchPublish(ctx, dbc, store, owner, job, youtube.PolicyInput{Title: in.Title, Description: in.Description, Tags: in.Tags, NotifySubscribers: in.NotifySubscribers, Shorts: in.Shorts})
}
func publishRevisionCompatible(job stitch.RenderJob, current stitch.Snapshot) bool {
	return youtube.RevisionCompatible(job, current)
}
func validatePortraitPreset(probe *ffmpeg.ProbeResult) error {
	return youtube.ValidatePortraitPreset(probe)
}
func validateCensorEvidence(raw []byte) error { return youtube.ValidateCensorEvidence(raw) }
func metadataContainsSource(metadata, source string) bool {
	return youtube.MetadataContainsSource(metadata, source)
}
