package templates

import (
	"context"
	"strings"
	"time"

	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/internal/discard"
)

type discardRecordsKey struct{}

type discardedItem struct {
	ID, OwnerID, Reason, Author string
	Created                     time.Time
}

// WithDiscardRecords adds active discard records to a render context for greyed editor rows.
func WithDiscardRecords(ctx context.Context, records []discard.Record) context.Context {
	items := make(map[string]discardedItem)
	for _, record := range records {
		if record.RestoredAt == nil {
			key := record.Type + "#" + record.ItemIdentity
			if _, exists := items[key]; !exists {
				items[key] = discardedItem{record.ID.String(), record.OwnerID, record.Reason, record.AuthorName, record.CreatedAt}
			}
		}
	}
	return context.WithValue(ctx, discardRecordsKey{}, items)
}

func findDiscard(ctx context.Context, itemType, identity string) (discardedItem, bool) {
	items, _ := ctx.Value(discardRecordsKey{}).(map[string]discardedItem)
	item, ok := items[itemType+"#"+identity]
	return item, ok
}

func findProjectDiscard(ctx context.Context, projectID string) (discardedItem, bool) {
	items, _ := ctx.Value(discardRecordsKey{}).(map[string]discardedItem)
	prefix := "project#" + projectID + "#"
	for key, item := range items {
		if strings.HasPrefix(key, prefix) {
			return item, true
		}
	}
	return discardedItem{}, false
}

// versionedAsset appends a cache-busting query parameter to a /static/dist/ path.
// The version is a content hash of all dist assets, set in request context by middleware.
func versionedAsset(ctx context.Context, path string) string {
	if v, ok := ctx.Value(ctxkeys.StaticVersion).(string); ok && v != "" {
		return path + "?v=" + v
	}
	return path
}
