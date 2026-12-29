package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/encode"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/storage"
)

type stitchCandidateArgs struct {
	ProjectID        string             `json:"project_id" jsonschema:"Stitch project UUID."`
	ExpectedRevision *int64             `json:"expected_revision" jsonschema:"Saved revision the operations apply against. A mismatch is a conflict and nothing is rendered."`
	Operations       []stitch.Operation `json:"operations" jsonschema:"Operations applied in memory. They are not saved."`
	FrameUS          *int64             `json:"frame_us,omitempty" jsonschema:"Project time in microseconds for one PNG frame. Send this or duration_us, not both."`
	DurationUS       *int64             `json:"duration_us,omitempty" jsonschema:"Proxy length in microseconds, from 1 to 4000000. The preview starts at 0. Send this or frame_us, not both."`
	settingsRaw      []json.RawMessage  `json:"-"`
}

func (a *stitchCandidateArgs) UnmarshalJSON(data []byte) error {
	type plain stitchCandidateArgs
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*a = stitchCandidateArgs(decoded)
	raw, err := operationSettingsRaw(data)
	if err != nil {
		return err
	}
	a.settingsRaw = raw
	return stitch.MarkExplicitCaptionPositions(data, a.Operations)
}

func stitchCandidateInputSchema() *jsonschema.Schema {
	schema, err := jsonschema.For[stitchCandidateArgs](nil)
	if err != nil {
		panic(err)
	}
	if ops := schema.Properties["operations"]; ops != nil {
		patchOperationItemSchema(ops.Items)
	}
	if duration := schema.Properties["duration_us"]; duration != nil {
		min, max := 1.0, 4000000.0
		duration.Minimum = &min
		duration.Maximum = &max
	}
	if frame := schema.Properties["frame_us"]; frame != nil {
		min := 0.0
		frame.Minimum = &min
	}
	return schema
}

func stitchCandidateDescription() string {
	return "Dry-run stitch operations against an owned project and return one PNG frame or a short MP4. Reads with Store.ReadSnapshot and does not call Store.Enable, so a legacy project is not initialized. Applies the operations in memory with stitch.Apply and does not Commit. It does not insert stitch_edits, stitch_jobs, or exports, and it does not import source captions. Send exactly one of frame_us or duration_us. duration_us is from 1 to 4000000 microseconds and the preview starts at 0. frame_us is one instant in microseconds. expected_revision must match; a mismatch returns revision_conflict and renders nothing. A render failure still returns the in-memory document, changed_ids, saved:false, and render_error. Requires mcp:write. " +
		stitchUnitsDescription() + " " + stitchOperationExamples()
}

func registerStitchCandidateTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "stitch_candidate_preview",
		Description: stitchCandidateDescription(),
		InputSchema: stitchCandidateInputSchema(),
	}, stitchCandidatePreview(dbc))
}

func validateCandidatePreview(a *stitchCandidateArgs) error {
	if a == nil || strings.TrimSpace(a.ProjectID) == "" {
		return fmt.Errorf("project_id is required")
	}
	if a.ExpectedRevision == nil {
		return fmt.Errorf("expected_revision is required")
	}
	if len(a.Operations) < 1 || len(a.Operations) > stitch.MaxExpandedOps {
		return fmt.Errorf("operations must contain 1-%d items", stitch.MaxExpandedOps)
	}
	switch {
	case a.FrameUS == nil && a.DurationUS == nil:
		return fmt.Errorf("frame_us or duration_us is required")
	case a.FrameUS != nil && a.DurationUS != nil:
		return fmt.Errorf("send frame_us or duration_us, not both")
	case a.FrameUS != nil && *a.FrameUS < 0:
		return fmt.Errorf("frame_us must be >= 0 microseconds")
	case a.DurationUS != nil && (*a.DurationUS < 1 || *a.DurationUS > 4_000_000):
		return fmt.Errorf("duration_us must be from 1 to 4000000 microseconds")
	}
	return nil
}

func stitchCandidatePreview(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchCandidateArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchCandidateArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if err := validateCandidatePreview(a); err != nil {
			return nil, nil, err
		}
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		store := stitch.NewStore(dbc)
		opened, err := store.ReadSnapshot(ctx, tok.UserID, id)
		if err != nil {
			return nil, nil, err
		}
		if opened.Revision != *a.ExpectedRevision {
			return &mcpsdk.CallToolResult{IsError: true}, map[string]any{"error": "revision_conflict", "current_revision": opened.Revision}, nil
		}
		ops := stitch.CanonicalizeOperationAliases(a.Operations)
		ops, err = mergeSetSettings(opened.Document.Settings, ops, a.settingsRaw)
		if err != nil {
			return nil, nil, err
		}
		applied, changed, err := stitch.Apply(opened.Document, ops)
		if err != nil {
			return nil, nil, err
		}
		if changed == nil {
			changed = []string{}
		}
		payload := map[string]any{
			"saved":       false,
			"dry_run":     true,
			"project_id":  uuidString(id),
			"revision":    opened.Revision,
			"document":    applied,
			"changed_ids": changed,
		}
		snapshot, renderErr := candidateRenderSnapshot(ctx, store, tok.UserID, id, opened.Revision, applied, a)
		if renderErr != nil {
			if ce, ok := renderErr.(*stitch.ConflictError); ok {
				return &mcpsdk.CallToolResult{IsError: true}, map[string]any{"error": "revision_conflict", "current_revision": ce.CurrentRevision}, nil
			}
			payload["render_error"] = renderErr.Error()
			return jsonResult(payload)
		}
		exports := strings.TrimSpace(os.Getenv("EXPORTS_DIR"))
		if exports == "" {
			exports = "/exports"
		}
		if a.FrameUS != nil {
			png, err := encode.RenderCanonicalFrame(ctx, dbc.Queries(ctx), exports, storage.MediaRoot(), snapshot, *a.FrameUS)
			if err != nil {
				payload["render_error"] = err.Error()
				return jsonResult(payload)
			}
			payload["mime"] = "image/png"
			payload["size_bytes"] = len(png)
			payload["frame_us"] = *a.FrameUS
			payload["width"] = snapshot.Document.Width
			payload["height"] = snapshot.Document.Height
			if len(png) > stitchFrameRawBudget || len(png) == 0 || !bytes.HasPrefix(png, pngSignature) {
				if len(png) > stitchFrameRawBudget {
					payload["render_error"] = stitchFrameTooLarge
				} else {
					payload["render_error"] = "renderer returned an invalid PNG"
				}
				return jsonResult(payload)
			}
			text, err := json.MarshalIndent(payload, "", "  ")
			if err != nil {
				return nil, nil, err
			}
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{
				&mcpsdk.TextContent{Text: string(text)},
				&mcpsdk.ImageContent{MIMEType: "image/png", Data: png},
			}}, nil, nil
		}
		data, err := encode.RenderCanonicalProxy(ctx, dbc.Queries(ctx), exports, storage.MediaRoot(), snapshot, 0, *a.DurationUS)
		if err != nil {
			payload["render_error"] = err.Error()
			return jsonResult(payload)
		}
		payload["mime"] = "video/mp4"
		payload["size_bytes"] = len(data)
		payload["duration_us"] = *a.DurationUS
		payload["width"] = snapshot.Document.Width
		payload["height"] = snapshot.Document.Height
		if int64(len(data)) > stitchMediaByteBudget || len(data) == 0 {
			if int64(len(data)) > stitchMediaByteBudget {
				payload["render_error"] = stitchMediaTooLarge
			} else {
				payload["render_error"] = "renderer returned an empty preview"
			}
			return jsonResult(payload)
		}
		text, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return nil, nil, err
		}
		return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{
			&mcpsdk.TextContent{Text: string(text)},
			&mcpsdk.EmbeddedResource{Resource: &mcpsdk.ResourceContents{
				URI:      "stitch://candidate/" + uuidString(id) + "/" + fmt.Sprint(opened.Revision),
				MIMEType: "video/mp4",
				Blob:     data,
			}},
		}}, nil, nil
	}
}

func candidateRenderSnapshot(ctx context.Context, store *stitch.Store, viewer, project pgtype.UUID, revision int64, doc stitch.Document, a *stitchCandidateArgs) (stitch.RenderSnapshot, error) {
	if a.DurationUS != nil {
		return store.FrameSnapshotDocument(ctx, viewer, project, revision, doc, stitch.ProxyRenderOptions(0, doc.Settings.CaptionMode, false, nil))
	}
	frame := int64(0)
	if a.FrameUS != nil {
		frame = *a.FrameUS
	}
	options := stitch.ResolveRenderOptions(stitch.RenderOptions{
		Format: "png", Quality: "high", CaptionMode: doc.Settings.CaptionMode, FrameTimeUS: frame,
	}, doc)
	return store.FrameSnapshotDocument(ctx, viewer, project, revision, doc, options)
}
