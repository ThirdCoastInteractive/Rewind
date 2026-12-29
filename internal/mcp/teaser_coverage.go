package mcp

import (
	"context"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func teaserVisualCoverage(ctx context.Context, dbc *db.DatabaseConnection, doc stitch.Document) map[string]any {
	if dbc == nil || dbc.Pool == nil {
		return stitch.VisualCoverage(ctx, nil, doc, false)
	}
	return stitch.VisualCoverage(ctx, dbc.Queries(ctx), doc, false)
}
func faceVisibleInPane(face *db.ListVideoFacesRow, pane stitch.TimelinePane, fit string, width, height int) bool {
	return stitch.FaceVisibleInPane(face, pane, fit, width, height)
}
