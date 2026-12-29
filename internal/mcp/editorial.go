package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/jsonschema-go/jsonschema"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"slices"
	"strings"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Deny new mutation tools by default for observer connections, including
// legacy handlers which predate scoped credentials.
func editorialReadScope(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
	return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
		tok := tokenFrom(ctx)
		if method == "tools/call" && tok != nil {
			call, ok := req.(*mcpsdk.CallToolRequest)
			if !ok || call.Params == nil || (requireWrite(ctx) != nil && !observerTool(call.Params.Name)) || (slices.Contains(tok.Scopes, "clipping:editor") && !ClippingTool(call.Params.Name)) {
				return nil, editorial.Denied
			}
		}
		return next(ctx, method, req)
	}
}
func observerTool(name string) bool {
	if spec, ok := editorial.Catalog[name]; ok {
		return !spec.Write
	}
	switch name {
	case "set_agent_status", "whoami", "current_time", "wiki_list", "wiki_get", "wiki_search", "wiki_history", "wiki_diff", "wiki_pages_for", "inspect_models", "inspect_settings", "check_teaser", "resolve_uri", "stitch_history", "stitch_effect_catalog", "stitch_render_status", "stitch_list_exports", "stitch_mix_meter", "snap_cut", "visual_index_status":
		return true
	}
	prefix, _, _ := strings.Cut(name, "_")
	return slices.Contains([]string{"list", "get", "search", "suggest", "find"}, prefix)
}

// ClippingTool is the delegation boundary for editing credentials. Publication,
// administrative actions, sharing and deleting media require separate authority.
func ClippingTool(name string) bool {
	if name == "claim_range" {
		return true
	}
	if spec := editorial.Catalog[name]; spec.Group == "models" {
		return (!spec.Write && name != "plan_model_download") || name == "consult_processing_model"
	}
	if name == "return_for_revision" {
		return false
	}
	if _, ok := editorial.Catalog[name]; ok || observerTool(name) {
		return true
	}
	switch name {
	case "clear_source_layout", "create_clip", "create_stitch_folder", "create_stitch_project", "create_teaser", "fork_stitch_project", "preview_caption_frame", "request_stitch_alignment", "return_stitch_from_review", "set_caption_import", "set_teaser_layout", "stitch_apply", "stitch_audio_preview", "stitch_candidate_preview", "stitch_frame", "stitch_from_timeline", "stitch_inspect", "stitch_preview", "stitch_redo", "stitch_undo", "stitch_wait", "style_teaser_captions", "update_stitch_caption", "update_stitch_project", "set_project_parent", "add_thumbnail_clipart", "add_thumbnail_layer", "add_thumbnail_plate", "add_thumbnail_sticker", "capture_subject_mask", "create_thumbnail", "crop_thumbnail_layer", "cut_thumbnail_background", "delete_thumbnail_layer", "describe_thumbnail_editor", "describe_thumbnail_templates", "import_thumbnail_spec", "make_thumbnail", "make_thumbnail_variants", "move_thumbnail_layer", "redo_thumbnail", "render_thumbnail", "reorder_thumbnail_layer", "repair_safe_zone", "set_project_thumbnail", "thumbnail_history", "undo_thumbnail", "align_transcript_words", "check_transcript_quality", "inspect_transcript_word_timings", "ml_runtime_health", "inspect_censor_lexicon":
		return true
	}
	return strings.HasPrefix(name, "set_thumbnail_")
}

func EditorialSchema(group string) *jsonschema.Schema {
	schema, e := jsonschema.For[editorial.Input](nil)
	if e != nil {
		panic(e)
	}
	fields := map[string]string{
		"models":               "model role level download_id preferences",
		"clipping-profiles":    "creator_id show_id channel_id scope target values preset wiki_slug feedback_id restore_revision refresh_profile",
		"clipping-jobs":        "video_ids title formats status instructions values preset task_id checkpoint refresh_profile project_ids show_id",
		"editorial-candidates": "candidate_id candidates",
		"episodes":             "project_ids compare_project_ids revisions ranges",
		"editorial-feedback":   "feedback_id categories scope expected_note_version",
		"review-batches":       "project_ids revisions",
		"edits":                "at_us ranges task_id",
		"packaging":            "title at_us ranges",
	}
	allowed := strings.Fields("video_id project_id job_id limit offset expected_revision operation_key reason options preview " + fields[group])
	for k := range schema.Properties {
		if !slices.Contains(allowed, k) {
			delete(schema.Properties, k)
		}
	}
	return schema
}

// EditorialOperationSchema is the request contract shared by MCP and OpenAPI.
func EditorialOperationSchema(name, group string) *jsonschema.Schema {
	schema := EditorialSchema(group)
	fields := map[string]string{
		"get_model_workspace":           "",
		"scan_processing_hardware":      "operation_key",
		"get_model_recommendations":     "role preferences",
		"browse_model_catalog":          "role offset limit",
		"get_model_details":             "model",
		"estimate_model_resources":      "model preferences",
		"plan_model_download":           "model options",
		"install_model":                 "model options operation_key",
		"get_model_downloads":           "",
		"pause_model_download":          "model download_id operation_key",
		"resume_model_download":         "model download_id operation_key",
		"cancel_model_download":         "model download_id operation_key",
		"prioritize_model_download":     "model download_id options operation_key",
		"repair_model_download":         "model download_id options operation_key",
		"benchmark_model":               "model level video_id options operation_key",
		"cancel_model_benchmark":        "download_id operation_key",
		"compare_models":                "model options",
		"assign_processing_model":       "model role expected_revision options operation_key",
		"get_model_resource_usage":      "",
		"get_processing_schedule":       "",
		"update_processing_preferences": "preferences expected_revision operation_key",
		"rollback_model":                "model options operation_key",
		"import_model":                  "model options operation_key",
		"remove_model":                  "model operation_key",
		"test_model":                    "model level options operation_key",
		"unload_model":                  "model operation_key",
		"load_model":                    "model operation_key",
		"consult_processing_model":      "role options operation_key",
		"get_clipping_job":              "job_id limit offset options",
		"get_clipping_job_tasks":        "job_id",
		"claim_clipping_task":           "job_id task_id operation_key expected_revision",
		"checkpoint_clipping_task":      "job_id task_id operation_key expected_revision checkpoint",
		"complete_clipping_task":        "job_id task_id operation_key expected_revision checkpoint",
		"save_clip_candidates":          "job_id operation_key candidates",
		"list_editorial_candidates":     "job_id limit offset",
		"get_editorial_candidate":       "job_id candidate_id",
		"update_editorial_candidate":    "job_id candidate_id expected_revision operation_key candidates",
		"create_project_from_candidate": "job_id candidate_id expected_revision operation_key options",
	}
	if group == "models" {
		for _, f := range strings.Fields(fields[name]) {
			if f == "operation_key" || f == "expected_revision" || f == "model" && name != "compare_models" || f == "download_id" && name != "repair_model_download" || f == "role" && (name == "assign_processing_model" || name == "consult_processing_model") || f == "preferences" && name == "update_processing_preferences" {
				schema.Required = append(schema.Required, f)
			}
		}
	}
	switch name {
	case "save_clip_candidates", "get_editorial_candidate", "update_editorial_candidate":
		schema.Required = strings.Fields(fields[name])
	case "create_project_from_candidate":
		schema.Required = []string{"job_id", "candidate_id", "expected_revision", "operation_key"}
	}
	if keys, ok := fields[name]; ok {
		allowed := strings.Fields(keys)
		for k := range schema.Properties {
			if !slices.Contains(allowed, k) {
				delete(schema.Properties, k)
			}
		}
	}
	return schema
}
func registerEditorial(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	for name, spec := range editorial.Catalog {
		desc := spec.Summary
		if spec.Write {
			desc += ". Requires mcp:write and an operation_key. Retry only with identical arguments."
		}
		mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: name, Description: desc, InputSchema: EditorialOperationSchema(name, spec.Group)}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *editorial.Input) (*mcpsdk.CallToolResult, any, error) {
			if in == nil {
				in = &editorial.Input{}
			}
			result, e := RunEditorial(ctx, dbc, tokenFrom(ctx), false, name, *in)
			if e != nil {
				return nil, nil, e
			}
			return jsonResult(result)
		})
	}
}

// RunEditorial uses the same database-backed authority for sessions, bearer
// clients and the built-in agent. Media calls inherit the original scope.
func RunEditorial(ctx context.Context, dbc *db.DatabaseConnection, t *db.APIToken, human bool, name string, in editorial.Input) (editorial.M, error) {
	if t == nil || !t.UserID.Valid || !slices.Contains(t.Scopes, "mcp:read") || plugin.LiveIngest() != nil {
		return nil, editorial.Denied
	}
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	u, e := dbc.Queries(ctx).SelectUserByID(ctx, t.UserID)
	if e != nil || !u.Enabled {
		return nil, editorial.Denied
	}
	identity := "local:" + t.UserID.String()
	if human {
		identity = "human:" + t.UserID.String()
	} else if t.ID.Valid {
		identity = "token:" + t.ID.String()
	}
	if name == "get_clipping_job" && !human && !t.ID.Valid && in.Options == nil {
		in.Options = editorial.M{"compact": true}
	}
	actor := editorial.Actor{Models: u.Role == "admin" && (human || (t.ID.Valid && !slices.Contains(t.Scopes, "clipping:editor") && slices.Contains(t.Scopes, "mcp:write"))), User: t.UserID, Identity: identity, Human: human, Write: slices.Contains(t.Scopes, "mcp:write"), Profiles: u.Role == "admin" && (human || slices.Contains(t.Scopes, "clipping:profiles:write"))}
	actor.CreatedBy = clippingAgent(withToken(ctx, t))
	if human {
		actor.CreatedBy = "manual"
	}
	var session *mcpsdk.ClientSession
	defer func() {
		if session != nil {
			session.Close()
		}
	}()
	svc := editorial.Service{DB: dbc, PreviewURL: SignStitchFrameURL, Media: func(callCtx context.Context, op string, args editorial.M) (editorial.M, error) {
		if _, nested := editorial.Catalog[op]; nested {
			return nil, errors.New("nested editorial call")
		}
		if session == nil {
			var err error
			session, err = scopedSessionWithCreator(ctx, dbc, t.UserID, t, actor.CreatedBy)
			if err != nil {
				return nil, err
			}
		}
		res, err := session.CallTool(callCtx, &mcpsdk.CallToolParams{Name: op, Arguments: args})
		if err != nil {
			return nil, err
		}
		out := editorial.M{}
		images := []string{}
		for _, c := range res.Content {
			switch item := c.(type) {
			case *mcpsdk.TextContent:
				if res.IsError {
					return nil, fmt.Errorf("%s: %.500s", op, item.Text)
				}
				var val any
				if json.Unmarshal([]byte(item.Text), &val) != nil {
					out["text"] = item.Text
					continue
				}
				if m, ok := val.(editorial.M); ok {
					for k, v := range m {
						out[k] = v
					}
				} else {
					out["items"] = val
				}
			case *mcpsdk.ImageContent:
				if len(images) < 8 && len(item.Data) < 3<<20 {
					images = append(images, "data:"+item.MIMEType+";base64,"+base64.StdEncoding.EncodeToString(item.Data))
				}
			}
		}
		if res.IsError {
			return nil, fmt.Errorf("%s failed", op)
		}
		if len(images) > 0 {
			out["images"] = images
		}
		return out, nil
	}}
	return svc.Run(ctx, actor, name, in)
}
func workflowEditorial(ctx context.Context, dbc *db.DatabaseConnection, a *workflowScope, out map[string]any) {
	if dbc == nil || dbc.Pool == nil || tokenFrom(ctx) == nil || plugin.LiveIngest() != nil {
		return
	}
	args := editorial.Input{Video: a.VideoID, Creator: a.CreatorID, Channel: a.ChannelID, Limit: 5}
	run := func(op string) (editorial.M, error) { return RunEditorial(ctx, dbc, tokenFrom(ctx), false, op, args) }
	p, e := run("get_clipping_profile")
	if e != nil {
		out["profile_status"] = "unavailable"
		return
	}
	out["profile"] = p
	out["workflow_version"] = editorial.Version
	out["next_action"] = "create_clipping_job only when the user requests an assignment"
	if a.VideoID == "" {
		return
	}
	if examples, e := run("get_approved_examples"); e == nil {
		out["examples"] = examples["items"]
	}
	if jobs, e := run("list_clipping_jobs"); e == nil {
		out["assignments"] = jobs["items"]
		if items, ok := jobs["items"].([]editorial.M); ok {
			for _, j := range items {
				if j["status"] != "active" {
					continue
				}
				args.Job, _ = j["id"].(string)
				args.Options = editorial.M{"compact": false}
				if job, e := run("get_clipping_job"); e == nil {
					out["active_job_id"] = args.Job
					out["assignment_profile"] = job["profile"]
					out["deliverables"] = job["projects"]
					out["next_action"] = job["next_action"]
				}
				break
			}
		}
	}
}
