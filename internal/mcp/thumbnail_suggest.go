package mcp

import (
	"context"
	"time"

	"thirdcoast.systems/rewind/internal/thumbs"
)

// thumbnailSuggestBudget is the whole suggest_thumbnail_frames call, including
// loudness, frame samples, and face lookups. N-74: a stopped face service must
// not hold the tool past this.
const thumbnailSuggestBudget = 10 * time.Second

func suggestThumbnailFrames(ctx context.Context, segments []thumbs.ProjectSegment, limit int, assets thumbs.SuggestionAssetSource, faces thumbs.SuggestionFaceSource) (map[string]any, error) {
	return suggestThumbnailFramesWithin(ctx, segments, limit, assets, faces, thumbnailSuggestBudget)
}

func suggestThumbnailFramesWithin(ctx context.Context, segments []thumbs.ProjectSegment, limit int, assets thumbs.SuggestionAssetSource, faces thumbs.SuggestionFaceSource, budget time.Duration) (map[string]any, error) {
	set, err := thumbs.SuggestFrameSet(ctx, thumbs.SuggestionRequest{Segments: segments, Limit: limit, Budget: budget}, assets, faces)
	if err != nil {
		return nil, err
	}
	return thumbnailSuggestionBody(set), nil
}

func thumbnailSuggestionBody(set thumbs.SuggestionSet) map[string]any {
	suggestions := set.Suggestions
	if suggestions == nil {
		suggestions = []thumbs.Suggestion{}
	}
	return map[string]any{"suggestions": suggestions, "partial": set.Partial}
}
