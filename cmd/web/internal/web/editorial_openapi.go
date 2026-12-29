package web

import (
	"strings"

	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/internal/mcp"
)

// Every resource alias is registered from editorialResources. Task operations
// use the same input schemas as MCP, including its nested selection types.
func editorialOpenPath(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, ":") {
			parts[i] = "{" + p[1:] + "}"
		}
	}
	return strings.Join(parts, "/")
}

func editorialSpec() obj {
	text, num, flag := obj{"type": "string"}, obj{"type": "integer", "format": "int64"}, obj{"type": "boolean"}
	uuid := obj{"type": "string", "format": "uuid"}
	record := func(props obj) obj { return obj{"type": "object", "properties": props} }
	array := func(item obj) obj { return obj{"type": "array", "items": item} }
	ref := func(name string) obj { return obj{"$ref": "#/components/schemas/" + name} }
	generic := obj{"type": "object"}
	paged := func(item obj) obj {
		return record(obj{"items": array(item), "next_offset": num, "has_more": flag, "total": num})
	}
	schemas := obj{
		"ProcessingModel":     record(obj{"id": text, "name": text, "runtime": text, "roles": array(text), "description": text, "revision": text, "variant": text, "license": text, "source": text, "download_bytes": num, "disk_bytes": num, "ram_bytes": num, "vram_bytes": num, "installed": flag, "loaded": flag, "tested": flag, "compatibility": text, "reason": text}),
		"ProcessingHardware":  record(obj{"fingerprint": text, "arch": text, "cpus": num, "physical_cores": num, "gpus": array(generic), "ram": num, "available": num, "disk_free": num, "disk_total": num, "read_bps": num, "backends": generic, "active": generic}),
		"ProcessingBenchmark": record(obj{"id": uuid, "model": text, "digest": text, "fingerprint": text, "level": text, "status": text, "error": text, "metrics": generic}),
		"ProcessingDownload":  record(obj{"id": text, "model": text, "runtime": text, "action": text, "status": text, "completed": num, "total": num, "error": text}),
		"Problem":             record(obj{"error": text, "message": text, "status": num}),
		"Interval":            record(obj{"start_us": num, "end_us": num}),
		"Source":              record(obj{"video_id": uuid, "title": text, "duration_seconds": num, "has_media": flag}),
		"Profile":             record(obj{"scope": text, "target": text, "revision": num, "origins": generic, "values": generic, "overrides": generic, "revisions": generic, "human_review": flag, "automatic_publication": flag}),
		"ProfileRevision":     record(obj{"scope": text, "target": text, "revision": num, "actor": text, "reason": text, "values_json": generic, "before": generic, "after": generic}),
		"Task":                record(obj{"id": uuid, "stage": text, "status": text, "revision": num, "expired": flag, "checkpoint": generic, "lease_until": obj{"type": []string{"string", "null"}, "format": "date-time"}}),
		"Job":                 record(obj{"id": uuid, "status": text, "revision": num, "title": text, "instructions": text, "formats": array(text), "profile": ref("Profile"), "sources": array(ref("Source")), "tasks": array(ref("Task")), "projects": array(ref("Project")), "candidates": array(ref("Candidate")), "events": array(ref("Event")), "next_action": text, "before": ref("Profile"), "after": ref("Profile")}),
		"Project":             record(obj{"project_id": uuid, "title": text, "revision": num, "review_status": text, "archived": flag, "note": text}),
		"Candidate":           record(obj{"id": uuid, "format": text, "title": text, "state": text, "revision": num, "ranges": array(record(obj{"video_id": uuid, "start_us": num, "end_us": num, "role": text})), "evidence": generic, "overlaps": array(generic)}),
		"Coverage":            record(obj{"duration_us": num, "eligible_us": num, "unique_us": num, "percent": obj{"type": "number"}, "projects": array(ref("Project")), "longform": array(ref("Interval")), "shortform": array(ref("Interval")), "repeated": array(ref("Interval")), "breaks": array(ref("Interval")), "uncovered": array(ref("Interval")), "delta_us": num, "added": array(ref("Interval")), "removed": array(ref("Interval")), "partial": flag}),
		"Feedback":            record(obj{"id": uuid, "state": text, "categories": array(text), "scope": text, "note": text, "note_version": num, "project_revision": num, "proposal": generic, "marks": array(generic)}),
		"Check":               record(obj{"code": text, "severity": text, "status": text, "location": text, "repair": text, "evidence": obj{}}),
		"Batch":               record(obj{"projects": array(record(obj{"project_id": uuid, "revision": num, "title": text, "ready": flag, "checks": array(ref("Check"))})), "ready": flag, "eligible": array(uuid), "submitted": array(uuid), "revisions": generic, "warnings": array(obj{})}),
		"Edit":                record(obj{"project_id": uuid, "revision": num, "before_us": num, "after_us": num, "preview_hash": text, "moved": generic, "changes": array(generic), "segments": array(generic), "captions": array(generic)}),
		"Pair":                record(obj{"title": text, "revision": num, "variant": text, "variants": generic, "thumbnail_id": obj{"type": []string{"string", "null"}}, "preview_url": text, "thumbnails": array(generic)}),
		"Readiness":           record(obj{"version": text, "arch": text, "memory_bytes": num, "free_bytes": num, "cpu_count": num, "manual_editing": flag, "presets": array(generic), "available_models": array(generic), "video": generic}),
		"Event":               record(obj{"id": num, "job_id": obj{"type": []string{"string", "null"}}, "operation": text}),
	}
	result := func(op string) obj {
		if editorial.Catalog[op].Group == "models" {
			switch op {
			case "get_model_details", "estimate_model_resources":
				return record(obj{"model": ref("ProcessingModel"), "preferences": generic, "benchmarks": array(ref("ProcessingBenchmark"))})
			case "get_model_workspace", "get_model_recommendations", "browse_model_catalog", "scan_processing_hardware", "get_model_downloads", "get_model_resource_usage", "get_processing_schedule", "compare_models":
				return record(obj{"admin": flag, "hardware": ref("ProcessingHardware"), "active": generic, "preferences": generic, "revision": num, "catalog": array(ref("ProcessingModel")), "total": num, "recommendations": array(record(obj{"role": text, "model": text, "reason": text})), "downloads": array(ref("ProcessingDownload")), "benchmarks": array(ref("ProcessingBenchmark")), "assignments": generic, "warnings": array(text), "waiting_reason": text, "scans": array(ref("ProcessingHardware")), "history": array(generic)})
			default:
				return record(obj{"model": text, "role": text, "action": text, "revision": num, "preferences": generic, "id": text, "status": text, "level": text, "download": generic, "plan": generic, "response": text, "used_alternate": flag})
			}
		}
		switch op {
		case "catalog":
			return obj{"type": "object", "additionalProperties": record(obj{"group": text, "summary": text, "write": flag})}
		case "openapi":
			return record(obj{"openapi": text, "paths": generic, "components": generic})
		case "events":
			return obj{"type": "string", "description": "SSE id and data fields. Data is a JSON Event. Resume with Last-Event-ID."}
		case "videos":
			name := obj{"type": []string{"string", "null"}}
			return paged(record(obj{"id": uuid, "title": text, "duration_seconds": obj{"type": []string{"integer", "null"}}, "creator": name, "channel": name, "show": name, "uploader": name, "upload_date": obj{"type": []string{"string", "null"}, "format": "date"}, "added_at": obj{"type": "string", "format": "date-time"}}))
		case "connections":
			return paged(record(obj{"id": uuid, "name": text, "scopes": array(text), "connected": flag, "last_used_at": obj{"type": []string{"string", "null"}, "format": "date-time"}}))
		case "delegate":
			return record(obj{"run_id": uuid, "job_id": uuid, "status": text})
		case "test_agent_connection":
			return record(obj{"authenticated": flag, "external": flag, "editing": flag, "profile_write": flag, "version": text})
		case "get_clipping_profile":
			return ref("Profile")
		case "record_validation_evidence":
			return record(obj{"id": num, "revision": num, "category": text, "status": text, "start_us": num, "end_us": num, "reason": text, "measurement": record(obj{"classification": text, "time_us": num, "subject_box": generic})})
		case "list_clipping_profiles", "get_profile_history":
			return paged(ref("ProfileRevision"))
		case "propose_profile_change", "return_for_revision":
			return ref("Feedback")
		case "list_clipping_jobs":
			return paged(ref("Job"))
		case "get_clipping_job_tasks":
			return paged(ref("Task"))
		case "claim_clipping_task", "checkpoint_clipping_task", "complete_clipping_task":
			return ref("Task")
		case "list_editorial_candidates", "save_clip_candidates", "update_editorial_candidate":
			return paged(ref("Candidate"))
		case "get_coverage_gap_context":
			return record(obj{"range": ref("Interval"), "transcript": obj{}, "frames": obj{}, "web_path": text})
		case "get_editorial_feedback":
			return paged(ref("Feedback"))
		case "get_pending_revisions", "get_approved_examples", "get_clipping_examples":
			return paged(ref("Project"))
		case "respond_to_revision":
			return ref("Project")
		case "get_review_audio_batch", "preview_project_contact_sheet", "get_project_preview", "cancel_project_preview":
			return record(obj{
				"project_id": uuid, "task_id": uuid, "kind": text, "revision": num, "completed": num, "total": num, "available": num, "has_more": flag, "next_offset": num,
				"status": obj{"type": "string", "enum": []string{"none", "queued", "running", "complete", "failed", "cancelled"}},
				"items":  array(record(obj{"start_us": num, "end_us": num, "asset_url": text, "status": text, "reason": text})),
				"error":  text,
			})
		case "get_thumbnail_candidates":
			return record(obj{"suggestions": array(generic), "partial": flag})
		}
		names := map[string]string{"clipping-profiles": "ProfileRevision", "clipping-jobs": "Job", "editorial-candidates": "Candidate", "episodes": "Coverage", "validation": "Batch", "review-batches": "Batch", "edits": "Edit", "packaging": "Pair", "setup": "Readiness"}
		return ref(names[editorial.Catalog[op].Group])
	}
	paths := obj{}
	security := []obj{{"session": []string{}}, {"agentToken": []string{}}}
	add := func(method, path, op, id, summary string, write bool) {
		path = editorialOpenPath(path)
		if paths[path] == nil {
			paths[path] = obj{}
		}
		responses := obj{}
		for code, description := range map[string]string{"400": "Invalid fields or request", "401": "Sign in or check the bearer credential", "403": "Operation not permitted", "404": "Resource not found", "409": "Stale revision, lease or conflicting retry", "415": "Send application/json", "500": "Storage or service failure"} {
			responses[code] = obj{"description": description, "content": obj{"application/json": obj{"schema": ref("Problem")}}}
		}
		success, media := "200", "application/json"
		if op == "delegate" {
			success = "202"
		}
		if op == "events" {
			media = "text/event-stream"
		}
		responses[success] = obj{"description": summary, "content": obj{media: obj{"schema": result(op)}}}
		entry := obj{"operationId": id, "summary": summary, "responses": responses}
		params := []obj{}
		param := func(name, location string, required bool, schema obj) {
			params = append(params, obj{"name": name, "in": location, "required": required, "schema": schema})
		}
		for _, key := range []string{"video_id", "job_id", "project_id"} {
			if strings.Contains(path, "{"+key+"}") {
				param(key, "path", true, uuid)
			}
		}
		switch method {
		case "GET":
			if op == "events" {
				param("Last-Event-ID", "header", false, num)
			}
			if op == "videos" {
				param("q", "query", false, text)
			}
			if op == "preview_title_cover_pair" {
				param("expected_revision", "query", true, num)
			}
			filters := map[string][]string{
				"list_clipping_jobs": {"video_id"}, "list_editorial_candidates": {"job_id"},
				"get_editorial_feedback": {"project_id", "job_id"}, "get_episode_coverage": {"job_id"},
				"get_rewind_capabilities": {"video_id"}, "validate_stitch_project": {"job_id"},
			}
			for _, key := range filters[op] {
				param(key, "query", op == "list_editorial_candidates", uuid)
			}
			switch op {
			case "videos", "list_clipping_jobs", "get_clipping_job", "list_editorial_candidates", "list_clipping_profiles", "get_editorial_feedback", "get_episode_coverage":
				param("limit", "query", false, obj{"type": "integer", "minimum": 1, "maximum": 100, "default": 40})
				param("offset", "query", false, obj{"type": "integer", "minimum": 0, "default": 0})
			}
		case "POST":
			var schema any
			if op == "delegate" {
				schema = record(obj{"instructions": text, "operation_key": text})
			} else {
				schema = mcp.EditorialOperationSchema(op, editorial.Catalog[op].Group)
			}
			entry["requestBody"] = obj{"required": true, "content": obj{"application/json": obj{"schema": schema}}}
			if write {
				param("Idempotency-Key", "header", false, obj{"type": "string", "minLength": 1, "maxLength": 200})
				entry["description"] = "Supply operation_key in the body or Idempotency-Key in the header. Reuse it only with identical input. Send expected_revision when modifying an existing revision."
			}
		}
		if op == "delegate" || op == "events" || op == "return_for_revision" {
			entry["security"] = security[:1]
		}
		if len(params) > 0 {
			entry["parameters"] = params
		}
		paths[path].(obj)[strings.ToLower(method)] = entry
	}
	for op, spec := range editorial.Catalog {
		add("POST", "/"+spec.Group+"/"+op, op, op, spec.Summary, spec.Write)
	}
	for _, route := range editorialResources {
		spec := editorial.Catalog[route.op]
		if route.op == "delegate" {
			spec = editorial.Spec{Summary: "Start the built-in assistant for an active assignment", Write: true}
		}
		add(route.method, route.path, route.op, "resource_"+route.op, spec.Summary, spec.Write)
	}
	for _, r := range [][3]string{
		{"/agent-connections", "connections", "Inspect last authenticated activity and authorized scopes"},
		{"/catalog", "catalog", "List available operations by name"},
		{"/openapi.json", "openapi", "Read the OpenAPI document"},
		{"/videos", "videos", "Find recorded episodes by title"},
		{"/events", "events", "Stream your editorial activity"},
	} {
		add("GET", r[0], r[1], r[1], r[2], false)
	}
	return obj{
		"openapi": "3.1.0", "info": obj{"title": "Rewind editorial API", "version": editorial.Version},
		"servers": []obj{{"url": "/api/v1"}}, "security": security, "paths": paths,
		"components": obj{"schemas": schemas, "securitySchemes": obj{
			"session":    obj{"type": "apiKey", "in": "cookie", "name": auth.SessionName},
			"agentToken": obj{"type": "http", "scheme": "bearer", "description": "Requires mcp:read. Changes require mcp:write. Trusted administrator credentials may also include clipping:profiles:write."},
		}},
	}
}
