package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"thirdcoast.systems/rewind/pkg/plugin"
	"time"

	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/internal/jsnum"
	"thirdcoast.systems/rewind/internal/search"
	"thirdcoast.systems/rewind/internal/showseg"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/captions"
)

const clippingInstructions = `For the clipping guide and show format, use get_clipping_workflow or get_shortform_workflow for portrait clips. Pass the source, creator, or channel when known.`

const watchFlagGuidance = "Start with list_flagged_moments for viewer requests for attention. Check the surrounding footage or transcript to find the full exchange. "

const clippingWorkflow = watchFlagGuidance + `Use find_clip_candidates to locate an exchange and get_transcript for its setup and ending. For parallel work, reserve the footage with claim_range before cutting. If claimed is false, choose another range. Pass the returned claim_id to create_clip or on each corresponding teaser or editorial candidate range. Save the ranges in Stitch. The guide covers cut length, compilations, music, covers, and review responses.`

func registerClippingTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "claim_range", Description: "Reserve [start,end) in source seconds before cutting. Requires mcp:write. On claimed=true pass claim_id to create_clip while the lease is active. On claimed=false choose another range. Claims expire automatically and are separate from permanent editorial coverage."}, claimRange(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_flagged_moments", Description: "Find moments viewers explicitly flagged in the Watch player, newest flags first. Pass video_id for one recording or omit it to find flags across the workspace. Start and optional end are source seconds. Use them to review the surrounding context."}, listFlaggedMoments(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_clipping_workflow", Description: "Get the clipping guide and any show format for the supplied source, creator, or channel."}, workflowPolicy(dbc, clippingWorkflow))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "find_clip_candidates", Description: "Find spoken moments for clipping. Segment start/end are a proposed spoken beat around the evidence timestamp, not the discussion window. Accepts alternative queries, returns compact evidence, context windows, ready-to-save segment objects, and continuation offsets. Read-only; review relevance before saving. For every occurrence, follow all pages."}, searchTranscriptPage(dbc, true))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "create_clip", Description: "Mark a clip on a video (in/out range) so it appears in the clip bank. Requires mcp:write."}, createClipMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "create_stitch_project", Description: "Assemble an editable stitch project from 1–100 owned clip ids in order. The same title and clip list returns the existing project and preserves edits. The same source ranges as another project return existing_work, allowed_action open_project, and that project's id. An alternate cut returns overlap_needs_override and stop. retryable false is final. A short inside one long-form, a compilation that shares under half of itself, and a bumper are allowed. Does not download or render. Does not prepend a title card unless include_title_card is true. Requires mcp:write."}, createStitchProjectMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_stitch_project", Description: "Return an owned stitch project's title, format, segment list (clips, title cards, transitions), YouTube description, tags, chapters, and playlist. Includes source_spans, the source video ranges on the project. Includes variants A, B, and C (title and thumbnail_asset_id). Empty A fields are filled from the live title and thumbnail. Includes review_status (empty, review, upload, or dropped). upload is the revision saved when the project was marked ready for upload; a newer revision is empty. dropped means a person archived it from review. Do not fix it, and do not resubmit it. Includes uploaded, the original review_note, and review_feedback with status, agent response, note version, and saved project revision. A retained review_note does not block resubmission. Use review_feedback.status to tell whether the note has a response for the current revision. review_feedback.status is dropped when the project was dropped."}, getStitchProjectMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "update_stitch_project", Description: "Update an owned stitch project: set title (revisioned; requires expected_revision and operation_key) and/or YouTube description, tags, chapters, and playlist (metadata-only updates do not bump revision). Every response includes the current revision, metadata_updated_at, and revision_unchanged; use the returned revision for the next revisioned edit. Nil metadata fields leave them unchanged. Optional variant is A, B, or C (default A). Variant A title also updates the live title. Variant B or C changes only that variant and leaves A's title and thumbnail alone. A nil title does not clear a variant title. Segment, format, and quality replacement are rejected; use stitch_apply. An approved project returns request_changes. retryable false is final. Requires mcp:write."}, updateStitchProjectMCP(dbc))
	srv.AddPrompt(&mcpsdk.Prompt{Name: "compile_spoken_moments", Description: "Find spoken evidence and assemble an editable stitch project, with a workflow suitable for small tool-calling models.", Arguments: []*mcpsdk.PromptArgument{{Name: "request", Description: "Speaker, topics, and intended compilation", Required: true}}}, func(_ context.Context, req *mcpsdk.GetPromptRequest) (*mcpsdk.GetPromptResult, error) {
		if req == nil || req.Params == nil || strings.TrimSpace(req.Params.Arguments["request"]) == "" {
			return nil, fmt.Errorf("request is required")
		}
		return &mcpsdk.GetPromptResult{Messages: []*mcpsdk.PromptMessage{{Role: "user", Content: &mcpsdk.TextContent{Text: clippingInstructions + "\n\n" + clippingWorkflow + "\n\nUser request: " + req.Params.Arguments["request"]}}}}, nil
	})
	registerAudioEditTools(srv, dbc)
	registerSpeakerTools(srv, dbc)
	registerSoundEventTools(srv, dbc)
	registerDeleteTools(srv, dbc)
}

type createClipArgs struct {
	ClaimID      string  `json:"claim_id,omitempty" jsonschema:"Required when cutting footage reserved with claim_range. Must cover this clip."`
	OperationKey string  `json:"operation_key,omitempty"`
	VideoID      string  `json:"video_id" jsonschema:"Video UUID"`
	Start        jsnum.F `json:"start" jsonschema:"Clip start in seconds"`
	End          jsnum.F `json:"end" jsonschema:"Clip end in seconds"`
	Title        string  `json:"title" jsonschema:"Clip title"`
}

type stitchProjectArgs struct {
	Title            string   `json:"title" jsonschema:"Project title, at most 200 characters"`
	ClipIDs          []string `json:"clip_ids" jsonschema:"1–100 owned clip UUIDs in editorial order. The same title and clip list returns the existing project."`
	IncludeTitleCard bool     `json:"include_title_card,omitempty" jsonschema:"Prepend a 4 second UnifrakturCook title card. Default false."`
}

func createClipMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *createClipArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *createClipArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		start, end := float64(a.Start), float64(a.End)
		if start < 0 || end <= start {
			return nil, nil, fmt.Errorf("end must be greater than start")
		}
		vid, err := parseUUID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireWorkspaceVideo(ctx, dbc.Queries(ctx), vid); err != nil {
			return nil, nil, err
		}
		title := strings.TrimSpace(a.Title)
		if title == "" {
			title = "Untitled clip"
		}
		q, tx, err := dbc.NewWithTX(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback(ctx)
		discards := discard.New(dbc.Pool)
		source := uuid.UUID(vid.Bytes)
		if err = discards.LockSource(ctx, tx, source); err != nil {
			return nil, nil, err
		}
		if err = discards.CheckAllowed(ctx, tx, tokenFrom(ctx).UserID.String(), source, "clip", stitch.SourceTimeUS(start), stitch.SourceTimeUS(end), ""); err != nil {
			return nil, nil, err
		}
		ref := ""
		if a.OperationKey != "" && plugin.LiveIngest() == nil {
			if len(a.OperationKey) > 200 {
				return nil, nil, fmt.Errorf("invalid operation key")
			}
			ref = tokenFrom(ctx).UserID.String() + ":" + a.OperationKey
			if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,17))", ref); err != nil {
				return nil, nil, err
			}
			prior, err := q.EditorialClip(ctx, ref)
			if err == nil {
				cid := prior.ID.String()
				if prior.CreatedBy != tokenFrom(ctx).UserID || prior.VideoID != vid || prior.StartTs != start || prior.EndTs != end || prior.Title != title || prior.ArchivedAt.Valid {
					return nil, nil, fmt.Errorf("clip key conflicts with existing work")
				}
				return jsonResult(map[string]any{"id": cid, "created_by": prior.CreatedByAgent, "video_id": a.VideoID, "start_ts": start, "end_ts": end, "duration": end - start, "title": title, "web_path": "/videos/" + a.VideoID + "/cut"})
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return nil, nil, err
			}
		}
		tok := tokenFrom(ctx)
		if err = stitch.CheckClipClaim(ctx, q, tok.UserID, tok.ID, vid, start, end, a.ClaimID); err != nil {
			return nil, nil, err
		}
		clip, err := q.CreateClip(ctx, &db.CreateClipParams{
			CreatedByAgent: clippingAgent(ctx),
			VideoID:        vid,
			StartTs:        start,
			EndTs:          end,
			Duration:       end - start,
			Title:          title,
			Description:    "",
			Color:          "#6ea8fe",
			Tags:           []byte("[]"),
			CreatedBy:      tokenFrom(ctx).UserID,
		})
		if err != nil {
			return nil, nil, err
		}
		if ref != "" {
			if err = q.MarkEditorialClip(ctx, &db.MarkEditorialClipParams{ID: clip.ID, SourceRef: ref}); err != nil {
				return nil, nil, err
			}
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		out := map[string]any{
			"id":         uuidString(clip.ID),
			"created_by": clip.CreatedByAgent,
			"video_id":   a.VideoID,
			"start_ts":   clip.StartTs,
			"end_ts":     clip.EndTs,
			"duration":   clip.Duration,
			"title":      clip.Title,
			"web_path":   "/videos/" + a.VideoID + "/cut",
		}
		if clip.Duration > 30 && plugin.LiveIngest() != nil {
			out["warning"] = "spoken beats are typically 8–25s"
		}
		return jsonResult(out)
	}
}

type stitchProjectIDArgs struct {
	ProjectID string `json:"project_id" jsonschema:"Stitch project UUID"`
}

type updateStitchProjectArgs struct {
	ProjectID        string                   `json:"project_id" jsonschema:"Stitch project UUID"`
	Title            *string                  `json:"title,omitempty"`
	Variant          string                   `json:"variant,omitempty" jsonschema:"A, B, or C. Default A. A mirrors the live project title."`
	Description      *string                  `json:"description,omitempty"`
	Tags             *[]string                `json:"tags,omitempty"`
	Chapters         *[]stitch.YouTubeChapter `json:"chapters,omitempty"`
	Playlist         *string                  `json:"playlist,omitempty"`
	Format           string                   `json:"format,omitempty"`
	Quality          string                   `json:"quality,omitempty"`
	ExpectedRevision *int64                   `json:"expected_revision,omitempty"`
	OperationKey     string                   `json:"operation_key,omitempty"`
	Segments         []map[string]any         `json:"segments,omitempty" jsonschema:"Use stitch_apply for segment edits"`
}

func getStitchProjectMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchProjectIDArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchProjectIDArgs) (*mcpsdk.CallToolResult, any, error) {
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		snap, e := stitch.NewStore(dbc).Get(ctx, tok.UserID, id)
		if e != nil {
			return nil, nil, e
		}
		var payload map[string]any
		if snap.Enabled {
			payload, err = stitchSnapshotPayload(snap)
			if err != nil {
				return nil, nil, err
			}
		} else {
			if snap.Document.Version > 0 {
				return nil, nil, stitch.ErrDisabled
			}
			project, err := dbc.Queries(ctx).GetStitchProject(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			var segments any
			if err = json.Unmarshal(project.Segments, &segments); err != nil {
				segments = []any{}
			}
			tags := project.Tags
			if tags == nil {
				tags = []string{}
			}
			chapters := snap.Chapters
			if chapters == nil {
				chapters = []stitch.YouTubeChapter{}
			}
			payload = map[string]any{
				"project_id":  uuidString(project.ID),
				"title":       project.Title,
				"format":      project.Format,
				"quality":     project.Quality,
				"description": project.Description,
				"tags":        tags,
				"chapters":    chapters,
				"playlist":    snap.Playlist,
				"segments":    segments,
				"web_path":    "/stitch/" + uuidString(project.ID),
			}
		}
		AttachProjectParent(ctx, dbc, id, payload)
		AttachProjectVariants(ctx, dbc, id, payload)
		if err = attachStitchReview(ctx, dbc, tok.UserID, id, payload); err != nil {
			return nil, nil, err
		}
		if err = attachSourceSpans(ctx, dbc, id, payload); err != nil {
			return nil, nil, err
		}
		return jsonResult(payload)
	}
}

func stitchSnapshotPayload(snap stitch.Snapshot) (map[string]any, error) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{}
	if err = json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func updateStitchProjectMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *updateStitchProjectArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *updateStitchProjectArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if len(a.Segments) > 0 {
			return nil, nil, fmt.Errorf("whole segment replacement is not supported; use stitch_apply")
		}
		if strings.TrimSpace(a.Format) != "" || strings.TrimSpace(a.Quality) != "" {
			return nil, nil, fmt.Errorf("legacy format or quality updates are unsupported; use stitch_apply with set_settings")
		}
		variant, variantErr := stitch.NormalizeVariant(a.Variant)
		if variantErr != nil {
			return nil, nil, variantErr
		}
		titleValue := ""
		hasTitle := false
		if a.Title != nil {
			titleValue = strings.TrimSpace(*a.Title)
			hasTitle = titleValue != ""
		}
		hasYouTube := a.Description != nil || a.Tags != nil || a.Chapters != nil || a.Playlist != nil
		if !hasTitle && !hasYouTube {
			return nil, nil, fmt.Errorf("provide title and/or description, tags, chapters, and playlist, or use stitch_apply")
		}
		if hasTitle && variant == stitch.VariantA && (a.ExpectedRevision == nil || strings.TrimSpace(a.OperationKey) == "") {
			return nil, nil, fmt.Errorf("expected_revision and operation_key are required for title updates")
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
		snap, err := store.Get(ctx, tok.UserID, id)
		if err != nil {
			return nil, nil, err
		}
		if hasTitle && variant == stitch.VariantA {
			ac := ActorFrom(ctx)
			r, commitErr := store.Commit(ctx, tok.UserID, id, *a.ExpectedRevision, a.OperationKey, stitch.Actor{Kind: string(ac.Kind), ID: ac.ID, Name: ac.ClientName}, "legacy project update", []stitch.Operation{{Type: "set_title", Title: titleValue}})
			if commitErr != nil {
				if refusal, data, callErr, ok := stitchToolRefusal(commitErr); ok {
					return refusal, data, callErr
				}
				return nil, nil, commitErr
			}
			snap = r.Snapshot
		}
		if hasTitle {
			if _, saveErr := store.SaveProjectVariant(ctx, tok.UserID, id, variant, &titleValue, nil); saveErr != nil {
				return nil, nil, saveErr
			}
		}
		if hasYouTube {
			desc := snap.Description
			tags := snap.Tags
			if tags == nil {
				tags = []string{}
			}
			chapters := snap.Chapters
			if chapters == nil {
				chapters = []stitch.YouTubeChapter{}
			}
			playlist := snap.Playlist
			if a.Description != nil {
				desc = *a.Description
			}
			if a.Tags != nil {
				tags = *a.Tags
			}
			if a.Chapters != nil {
				chapters = *a.Chapters
			}
			if a.Playlist != nil {
				playlist = *a.Playlist
			}
			snap, err = store.SetYouTubePackaging(ctx, tok.UserID, id, desc, tags, chapters, playlist)
			if err != nil {
				return nil, nil, err
			}
		}
		return stitchProjectUpdateResult(ctx, dbc, tok.UserID, id, snap, !hasTitle || variant != stitch.VariantA)
	}
}

func stitchProjectUpdateResult(ctx context.Context, dbc *db.DatabaseConnection, owner, project pgtype.UUID, response any, revisionUnchanged bool) (*mcpsdk.CallToolResult, any, error) {
	var revision int64
	var updatedAt time.Time
	if err := func() error {
		v, err := sqlcQueries(dbc).ClippingStitchProjectUpdateResultArgs(ctx, project, owner)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&revision, v.Revision); err != nil {
			return err
		}
		if err = sqlcAssign(&updatedAt, v.UpdatedAt); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(response)
	if err != nil {
		return nil, nil, err
	}
	result := map[string]any{}
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, nil, err
	}
	result["revision"] = revision
	result["metadata_updated_at"] = updatedAt.UTC()
	result["revision_unchanged"] = revisionUnchanged
	AttachProjectVariants(ctx, dbc, project, result)
	return jsonResult(result)
}

func createStitchProjectMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchProjectArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchProjectArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		title := strings.TrimSpace(a.Title)
		if title == "" {
			return nil, nil, fmt.Errorf("title is required")
		}
		if len(title) > 200 {
			return nil, nil, fmt.Errorf("title must be at most 200 characters")
		}
		if len(a.ClipIDs) < 1 || len(a.ClipIDs) > 100 {
			return nil, nil, fmt.Errorf("supply 1–100 clip ids")
		}
		user := tokenFrom(ctx).UserID
		ids := make([]pgtype.UUID, 0, len(a.ClipIDs))
		canonical := make([]string, 0, len(a.ClipIDs))
		seen := map[pgtype.UUID]struct{}{}
		for _, raw := range a.ClipIDs {
			id, err := parseUUID(raw)
			if err != nil {
				return nil, nil, err
			}
			if _, ok := seen[id]; ok {
				return nil, nil, fmt.Errorf("duplicate clip id")
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
			canonical = append(canonical, uuidString(id))
		}
		sum := uuid.NewSHA1(uuid.NameSpaceURL, []byte("rewind://stitch-from-clips/"+uuidString(user)+"/"+title+"/"+strings.Join(canonical, ",")))
		project := pgtype.UUID{Bytes: sum, Valid: true}
		q, tx, err := dbc.NewWithTX(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, `SELECT set_config('rewind.actor', 'bot', true)`); err != nil {
			return nil, nil, err
		}
		discards := discard.New(dbc.Pool)
		clips := make([]*db.Clip, 0, len(ids))
		sources := make([]uuid.UUID, 0, len(ids))
		for _, id := range ids {
			clip, err := q.GetClip(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			if clip.CreatedBy != user {
				return nil, nil, fmt.Errorf("clip access denied")
			}
			if err = requireWorkspaceVideo(ctx, q, clip.VideoID); err != nil {
				return nil, nil, err
			}
			clips = append(clips, clip)
			sources = append(sources, uuid.UUID(clip.VideoID.Bytes))
		}
		if err = discards.LockSources(ctx, tx, sources); err != nil {
			return nil, nil, err
		}
		for _, clip := range clips {
			if err = discards.CheckAllowed(ctx, tx, user.String(), uuid.UUID(clip.VideoID.Bytes), "segment", stitch.SourceTimeUS(clip.StartTs), stitch.SourceTimeUS(clip.EndTs), ""); err != nil {
				return nil, nil, err
			}
		}
		n, err := q.CreateStitchProjectWithID(ctx, &db.CreateStitchProjectWithIDParams{ID: project, CreatedBy: user, Title: title, CreatedByAgent: clippingAgent(ctx)})
		if err != nil {
			return nil, nil, err
		}
		if n == 0 {
			existing, err := q.GetStitchProject(ctx, project)
			if err != nil {
				return nil, nil, err
			}
			if existing.CreatedBy != user {
				return nil, nil, fmt.Errorf("project access denied")
			}
			if err = tx.Commit(ctx); err != nil {
				return nil, nil, err
			}
			result := stitchProjectResult(project)
			result["created_by"] = existing.CreatedByAgent
			return jsonResult(result)
		}
		rawSegments := make([]map[string]any, 0, len(ids)+1)
		for _, clip := range clips {
			rawSegments = append(rawSegments, map[string]any{
				"type":     "clip",
				"clip_id":  uuidString(clip.ID),
				"video_id": uuidString(clip.VideoID),
				"title":    clip.Title,
				"start_ts": clip.StartTs,
				"end_ts":   clip.EndTs,
				"duration": clip.Duration,
			})
		}
		if a.IncludeTitleCard {
			rawSegments = withGothicTitleCard(title, rawSegments)
		}
		payload, err := json.Marshal(rawSegments)
		if err != nil {
			return nil, nil, err
		}
		initialized, err := stitch.InitializeFromLegacy(ctx, tx, user, project, title, "mp4", "high", payload, []byte("[]"))
		if err != nil {
			return nil, nil, fmt.Errorf("initialize stitch project: %w", err)
		}
		if err = stitch.RefuseSameWork(ctx, tx, project, stitch.Document{}, initialized, stitch.Actor{Kind: "agent", ID: ActorFrom(ctx).ID, Name: ActorFrom(ctx).ClientName}); err != nil {
			if refusal, data, callErr, ok := stitchToolRefusal(err); ok {
				return refusal, data, callErr
			}
			return nil, nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		stitch.NoteProjectChange(ctx, dbc, project, true)
		result := stitchProjectResult(project)
		result["created_by"] = clippingAgent(ctx)
		return jsonResult(result)
	}
}

func stitchProjectResult(project pgtype.UUID) map[string]any {
	id := uuidString(project)
	return map[string]any{"project_id": id, "web_path": "/stitch/" + id, "status": "editable", "render_queued": false}
}

func gothicTitleCard(text string) map[string]any {
	return map[string]any{
		"type":       "title",
		"text":       strings.TrimSpace(text),
		"duration":   4.0,
		"bg_color":   "#000000",
		"text_color": "#f5f0e6",
		"font":       "UnifrakturCook",
		"font_size":  56,
		"position":   "center",
	}
}

func withGothicTitleCard(title string, segments []map[string]any) []map[string]any {
	if strings.TrimSpace(title) == "" {
		return segments
	}
	for _, seg := range segments {
		kind, _ := seg["type"].(string)
		if kind == "title" {
			return segments
		}
	}
	out := make([]map[string]any, 0, len(segments)+1)
	out = append(out, gothicTitleCard(title))
	return append(out, segments...)
}

func compileClipQueries(query string, queries []string) ([]search.Result, string, error) {
	if strings.TrimSpace(query) != "" {
		if len(queries) != 0 {
			return nil, "", fmt.Errorf("supply query or queries, not both")
		}
		queries = []string{query}
	}
	if len(queries) == 0 || len(queries) > 8 {
		return nil, "", fmt.Errorf("supply 1–8 alternative queries")
	}
	compiled := make([]search.Result, 0, len(queries))
	parts := make([]string, 0, len(queries))
	for _, q := range queries {
		if len(q) > 500 {
			return nil, "", fmt.Errorf("each query must be at most 500 bytes")
		}
		c := search.Compile(q)
		if c.TSQuery == "" {
			return nil, "", fmt.Errorf("each query needs a positive searchable word")
		}
		compiled = append(compiled, c)
		parts = append(parts, "("+c.TSQuery+")")
	}
	return compiled, strings.Join(parts, " | "), nil
}

func matchedClipEvidence(cues []captions.Cue, index int, queries []search.Result) string {
	for _, q := range queries {
		if evidence := matchedCueEvidence(cues, index, q); evidence != "" {
			return evidence
		}
	}
	return ""
}

func clipSearchResult(passages []map[string]any, offset int32, passageOffset int, more bool) (*mcpsdk.CallToolResult, any, error) {
	next := "Review candidates, deduplicate overlapping ranges, then create_clip for each selected beat and create_stitch_project with those clip ids. Indexed transcript search is not proof of exhaustive coverage."
	if more {
		next = "Call the same search with offset=next_offset and passage_offset=next_passage_offset, keeping queries and scope unchanged."
	}
	return jsonResult(map[string]any{"returned_match_count": len(passages), "passages": passages, "next_offset": offset, "next_passage_offset": passageOffset, "has_more_candidates": more, "coverage": "available indexed transcripts only; alternative languages can repeat a moment", "next_action": next})
}

func compactClipCandidate(row *db.SearchTranscriptsRow, hit passageCandidate, windows []*db.ListContextWindowsForVideoRow, labels []showseg.RangeLabel) map[string]any {
	var videoDur float64
	if row.DurationSeconds != nil {
		videoDur = float64(*row.DurationSeconds)
	}
	start, end := spokenBeatBounds(hit, videoDur)
	windowID := ""
	if w := containingWindow(hit); w != nil && !spanCitesAd(w, windows, labels) {
		windowID = w.ID
	}
	lang := language.Tag(row.Lang).String()
	evidence, _ := json.Marshal(map[string]any{"text": hit.MatchEvidence, "timestamp": hit.Timestamp, "language": lang})
	segment := planSegmentInput{VideoID: uuidString(row.VideoID), Start: start, End: end, ContextWindowID: windowID, MatchEvidence: json.RawMessage(evidence)}
	contexts := make([]map[string]any, 0)
	for _, w := range windowsIntersecting(windows, hit.ContextStart, hit.ContextEnd) {
		if isAdWindow(w, labels) {
			continue
		}
		contexts = append(contexts, map[string]any{"id": uuidString(w.ID), "start": w.StartTs, "end": w.EndTs, "title": w.Title})
	}
	out := map[string]any{"video_id": segment.VideoID, "title": row.Title, "uploader": row.Uploader, "upload_date": formatUploadDate(row.UploadDate), "language": lang, "timestamp": hit.Timestamp, "evidence": hit.MatchEvidence, "context": captions.PlainText(hit.Cues), "context_windows": contexts, "bounds_source": "spoken_beat", "segment": segment, "media_status": map[bool]string{true: "catalog-only", false: "playable"}[row.Media == "metadata"], "web_path": fmt.Sprintf("/videos/%s?t=%.3f", segment.VideoID, hit.Timestamp)}
	if row.DurationSeconds != nil {
		out["duration_seconds"] = *row.DurationSeconds
	}
	return out
}

// spokenCueEnd is the utterance end for one cue. YouTube auto-captions often
// stamp a ~10ms point; that line lasts until the next cue starts.
func spokenCueEnd(cues []captions.Cue, i int) float64 {
	c := cues[i]
	if c.End-c.Start >= 0.4 {
		return c.End
	}
	if i+1 < len(cues) && cues[i+1].Start > c.Start {
		return cues[i+1].Start
	}
	return c.Start + 6
}

// spokenBeatBounds is the matching cue around hit.Timestamp, not the discussion window.
func spokenBeatBounds(hit passageCandidate, videoDur float64) (start, end float64) {
	i := spokenBeatCueIndex(hit)
	if i < 0 {
		return clampSpokenBeat(hit.Timestamp, hit.Timestamp+8, videoDur)
	}
	start = hit.Cues[i].Start
	end = spokenCueEnd(hit.Cues, i)
	// Point-like cues already end at the next line; do not also swallow it.
	if hit.Cues[i].End-hit.Cues[i].Start >= 0.4 && i+1 < len(hit.Cues) && hit.Cues[i+1].Start-end <= 0.45 {
		end = max(end, spokenCueEnd(hit.Cues, i+1))
	}
	start, end = max(0, start-0.15), end+0.25
	if end-start > 25 {
		end = start + 25
	}
	return clampSpokenBeat(start, end, videoDur)
}

func spokenBeatCueIndex(hit passageCandidate) int {
	best := -1
	bestDist := 0.0
	for i, cue := range hit.Cues {
		if cue.Start > hit.Timestamp || hit.Timestamp > cue.End {
			continue
		}
		d := hit.Timestamp - cue.Start
		if best < 0 || d < bestDist {
			best, bestDist = i, d
		}
	}
	if best >= 0 {
		return best
	}
	for i, cue := range hit.Cues {
		d := cue.Start - hit.Timestamp
		if d < 0 {
			d = -d
		}
		if best < 0 || d < bestDist {
			best, bestDist = i, d
		}
	}
	return best
}

func clampSpokenBeat(start, end, videoDur float64) (float64, float64) {
	start = max(0, start)
	if end <= start {
		end = start + 4
	}
	if videoDur > 0 {
		start = min(start, videoDur)
		end = min(end, videoDur)
	}
	if end <= start {
		end = start
	}
	return start, end
}
