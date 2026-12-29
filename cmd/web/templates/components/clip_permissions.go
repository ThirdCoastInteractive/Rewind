package components

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"time"
)

type clipViewerKey struct{}
type clipViewer struct {
	user      pgtype.UUID
	manageAll bool
}

type clipDiscardKey struct{}
type ClipDiscardInfo struct {
	Reason, Author string
	Created        time.Time
}

// WithClipDiscards adds the source's already-loaded discard records to template context.
func WithClipDiscards(ctx context.Context, records []discard.Record) context.Context {
	byID := make(map[string]ClipDiscardInfo)
	for _, record := range records {
		if record.Type == "clip" && record.RestoredAt == nil {
			if _, err := uuid.Parse(record.ItemIdentity); err == nil {
				if _, exists := byID[record.ItemIdentity]; !exists {
					byID[record.ItemIdentity] = ClipDiscardInfo{record.Reason, record.AuthorName, record.CreatedAt}
				}
			}
		}
	}
	return context.WithValue(ctx, clipDiscardKey{}, byID)
}

func discardedClip(ctx context.Context, id string) (ClipDiscardInfo, bool) {
	byID, _ := ctx.Value(clipDiscardKey{}).(map[string]ClipDiscardInfo)
	info, ok := byID[id]
	return info, ok
}

// WithClipViewer makes ownership explicit for both initial SSR and SSE patches.
func WithClipViewer(ctx context.Context, user pgtype.UUID, manageAll bool) context.Context {
	return context.WithValue(ctx, clipViewerKey{}, clipViewer{user, manageAll})
}

func canManageClip(ctx context.Context, clip *db.Clip) bool {
	viewer, ok := ctx.Value(clipViewerKey{}).(clipViewer)
	return ok && clip != nil && (viewer.manageAll || viewer.user == clip.CreatedBy)
}
