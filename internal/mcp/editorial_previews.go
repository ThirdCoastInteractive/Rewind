package mcp

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// RunEditorialPreviews uses the same canonical renderers as the synchronous
// single-frame editor. Credential, assignment, access and revision checks are
// renewed during processing by the queue. No client secret enters the queue.
func RunEditorialPreviews(ctx context.Context, dbc *db.DatabaseConnection) {
	if plugin.LiveIngest() != nil {
		return
	}
	editorial.RunPreviewWorkers(ctx, dbc, func(ctx context.Context, task *db.EditorialPreview, sample editorial.Range) (editorial.M, error) {
		var out editorial.M
		var key string
		var e error
		switch task.Kind {
		case "audio":
			out, key, e = renderAudioSample(ctx, dbc, task.OwnerID, &stitchAudioPreviewArgs{ProjectID: task.ProjectID.String(), Revision: &task.Revision, StartUS: sample.Start, EndUS: sample.End})
		case "frames":
			at := sample.Start + (sample.End-sample.Start)/2
			out, key, e = renderCaptionSample(ctx, dbc, task.OwnerID, uuid.UUID(task.ProjectID.Bytes), &captionFramePreviewArgs{ProjectID: task.ProjectID.String(), Revision: &task.Revision, TimeUS: &at})
		default:
			return nil, errors.New("unsupported preview format")
		}
		if e != nil {
			return nil, e
		}
		diskID, e := stitch.PersistPreview(key)
		if e != nil {
			return nil, e
		}
		out["cache_id"] = diskID
		return out, nil
	})
}
