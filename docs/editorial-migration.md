# Migrate self-hosted clipping to workflow 1.0

Existing projects stay in Stitch. Follow this guide if you want to track an edit as a Clipping assignment or update an agent integration.

## Update an existing installation

Finish active captures and exports. Keep your `.env`, database and media folders in place when adding the new release files. If you use 0.2.x, check the [configuration changes](configuration.md#upgrading-from-02x) first. Choose **Update** in the [launcher](getting-started.md#maintenance). Rewind applies database changes at startup.

## Connect an agent

Confirm `get_rewind_capabilities` reports version `1.0`. An external client should make its own authenticated `test_agent_connection` request. Existing credentials retain their original permissions. Only issue a profile-writing token to a trusted administrator's agent. Remove superseded local copies of public skills from agent search paths after checking for private customizations. Use the seven [bundled workflows](mcp.md#agent-skills).

## Track an existing edit in Clipping

1. Open the project in Stitch and check its timeline and captions. Verify playback from the existing recordings folder. A missing recording can leave an intact project offline.
2. Find the complete source with `get_video`, list existing assignments with `list_clipping_jobs` and compare `list_stitch_projects` for the source. Start an assignment only when requested. Attach verified project IDs using `create_clipping_job` or `update_clipping_job`. Keep the original cut, revision and review decision. Never reassemble an already edited candidate to reconcile the job.
3. Recompute `get_episode_coverage` and `validate_clipping_job`. Inspect unresolved source mappings, review feedback and missing renders separately. Keep unclassified historical notes in their original wording.
4. Review the resolved profile for the source. Use the [wiki import procedure](clipping.md#import-an-existing-preference) for specific measurable preferences. Compare revisions and apply only the reviewed fields. Preview a profile refresh before changing an active job.
5. Verify the next available task and checkpoint, pending revisions, selected cover and approved project state. Keep publication disabled unless separately requested.

Storage cleanup protects recordings linked to a clipping assignment, including its saved review history. The deletion preview lists each blocking assignment. A cleanup claim also prevents new work from linking to footage that is already being removed.

## Change clients and automations

The [route inventory](editorial-routes.md) groups self-hosted browser and HTTP operations by the responsibility they keep. The [MCP finder](../.agents/skills/rewind-clip/references/mcp-tools.md) covers task operations and advanced tools. Read `GET /api/v1/catalog` for registered operations and `GET /api/v1/openapi.json` for request, response and authentication details. Use explicit `video_id`, `project_id`, `job_id` and `task_id` fields in this API. They identify different objects.

Use the [tool finder](../.agents/skills/rewind-clip/references/mcp-tools.md) for the operation inventory and the connected server's `tools/list` for schemas. Editorial HTTP resources are under `/api/v1`. Send a fresh `operation_key` on each mutation and the current `expected_revision` where applicable. Repeat an identical request with the same key after a network interruption. On conflict, reread the object and build a fresh request. Page through lists with `limit` and `offset`.

| Responsibility | Workflow 1.0 |
| --- | --- |
| Current guide, show format and instructions | Keep `get_clipping_workflow` and `get_shortform_workflow`. Read `get_clipping_profile` for field values and origins. |
| Temporary checklists and handoffs | Use `create_clipping_job`, `get_clipping_job_tasks`, `claim_clipping_task`, `checkpoint_clipping_task` and `complete_clipping_task`. |
| Source analysis and viewer marks | Retain transcript, context, flags and judgment tools for evidence. Persist editorial decisions through `save_clip_candidates` and `update_editorial_candidate`. |
| Assembly | Prefer `create_project_from_candidate` for assignments. Keep individual source clip, Stitch, portrait and timeline operations for direct editing. |
| Manual interval accounting | Use `get_episode_coverage`, `compare_episode_coverage` and `get_coverage_gap_context`. Keep transcript completeness separate. |
| Edit reconstruction | Use `get_edit_context`, `preview_edit_changes` and `extend_stitch_project`. Keep Stitch inspection, effects, crop and caption operations for precise adjustments. |
| Listening and visual inspection | Queue `get_review_audio_batch` or `preview_project_contact_sheet` at a saved revision. Read `get_project_preview` using the returned task ID and project ID. Use `cancel_project_preview` to stop outstanding work. Individual frame and sound previews remain available for close inspection. |
| Observations and human confirmation | Save the affected time range, finding and revision with `record_validation_evidence`. Only a human can confirm a blocking framing defect. Use `get_validation_evidence` to check the current result. |
| Retired `/stitch/review` and `/stitch/review/approved` routes | Link to `/review` or `/review/approved`. For a specific cut, use `/review/queue?id={project_id}`. |
| Retired `/stitch/review/{id}/preview` | Use `/review/{id}/preview`. Review decisions use the version supplied by the current queue entry. Refresh an old tab before deciding. |
| Packaging | Use `get_thumbnail_candidates`, `preview_title_cover_pair` and `select_project_packaging`. Retain native artwork, font, render and variant tools. |
| Readiness | Use `validate_stitch_project`, `get_validation_evidence` and `validate_clipping_job`. Retain file-specific export and publication checks. |
| Retired `mark_stitch_ready_for_review` | Use `prepare_review_batch`, `submit_review_batch` with a project revision map, then `get_review_batch`. For returned work use `respond_to_revision` with both note and project versions. |
| Freeform review follow-up | Use `get_pending_revisions`, `get_editorial_feedback` and `propose_profile_change`. Preserve human approvals, drops and scheduling controls. |
| Model management | Self-hosted installations use [Models & processing](models.md) and `GET /api/v1/models`. Replace `inspect_models` with `get_model_workspace` and `manage_model` with the action-specific operations under `/api/v1/models/`. Assign tested models with `assign_processing_model` and change resource limits with `update_processing_preferences`. Both require the current workspace revision. Existing choices survive upgrades. |
| Installation and models | Run Docker maintenance on the host. Check `get_rewind_capabilities` and `get_processing_readiness` before choosing model-dependent work. |

After reconciling review decisions, use `complete_clipping_job` to finish the assignment. Scheduling and publication require separate human authorization.
