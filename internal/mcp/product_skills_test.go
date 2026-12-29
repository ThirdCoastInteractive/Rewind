package mcp

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/pkg/plugin"
)

var mediaTasks = map[string]string{
	"Creative productions and media previews":          "creative_inspect creative_apply creative_run branding_search branding_inspect branding_preview branding_apply",
	"Finding episodes, passages and source media":      "discard find_clip_candidates find_loud_moments find_segments_by_person find_silences find_unclipped_moments get_context_windows get_index_status get_related get_transcript get_video get_video_assets get_video_contact_sheet get_video_coverage get_video_frames get_video_readiness index_channel_catalog index_channel_descriptions index_creator_catalog index_url index_visual_range list_channel_catalog list_channel_videos list_clips list_discards list_flagged_moments list_markers list_new_videos list_ready_episodes list_show_videos list_skip_sections list_storage list_unclipped_backlog remove_skip_section resolve_uri search_channel search_library search_transcripts search_unclipped_topics search_visual_moments skip_section snap_cut suggest_clip_boundaries suggest_show_segments undiscard visual_index_status",
	"Assembling clips, portrait cuts and compilations": "archive_clips archive_stitch_project archive_stitch_projects cancel_stitch_exports check_teaser claim_range clear_source_layout create_clip create_stitch_folder create_stitch_project create_teaser delete_caption_preset delete_clips delete_stitch_export delete_stitch_folder delete_stitch_project delete_stitch_render_job fork_stitch_project get_caption_import get_clipping_workflow get_shortform_workflow get_source_layout get_stitch_alignment_status get_stitch_captions get_stitch_export get_stitch_export_queue get_stitch_project list_caption_presets list_stitch_access list_stitch_folders list_stitch_projects list_stitch_review move_stitch_export move_stitch_project pause_stitch_worker preview_caption_frame publish_stitch_youtube rename_stitch_folder reorder_stitch_exports request_stitch_alignment restore_clips resume_stitch_worker retry_stitch_export retry_stitch_exports return_stitch_from_review return_stitch_to_review save_caption_preset set_caption_import set_stitch_concurrency set_stitch_export_priority set_stitch_export_worker set_teaser_layout share_stitch_project stitch_apply stitch_confirm_overlap stitch_audio_preview stitch_candidate_preview stitch_effect_catalog stitch_export stitch_export_batch stitch_frame stitch_from_timeline stitch_history stitch_inspect stitch_list_exports stitch_mix_meter stitch_preview stitch_redo stitch_render_status stitch_undo stitch_wait style_teaser_captions suggest_stack_layout suggest_teasers unarchive_stitch_project unlock_uploaded_stitch unshare_stitch_project update_stitch_caption update_stitch_project upload_youtube_captions",
	"Building covers and working with their assets":    "add_thumbnail_clipart add_thumbnail_layer add_thumbnail_plate add_thumbnail_sticker archive_library_asset cancel_image_job capture_subject_mask create_library_upload create_thumbnail crop_thumbnail_layer cut_thumbnail_background delete_library_version delete_thumb_style delete_thumbnail delete_thumbnail_layer delete_thumbnail_template describe_thumbnail_editor describe_thumbnail_templates finalize_library_upload get_image_job get_library_asset get_thumbnail get_thumbnail_template import_library_url import_thumbnail_spec library_stats list_fonts list_library_assets list_thumb_styles list_thumbnail_examples list_thumbnail_templates list_thumbnails make_thumbnail make_thumbnail_variants move_thumbnail_layer redo_thumbnail render_thumbnail reorder_thumbnail_layer repair_safe_zone save_library_asset save_thumb_style save_thumbnail_template search_clipart search_library_assets set_project_thumbnail set_thumbnail_bobblehead set_thumbnail_border set_thumbnail_frame set_thumbnail_grade set_thumbnail_layer_lock set_thumbnail_layer_visible set_thumbnail_layout set_thumbnail_mask set_thumbnail_pop set_thumbnail_shadow set_thumbnail_style set_thumbnail_text set_thumbnail_tilt set_thumbnail_vignette set_youtube_thumbnail submit_image_job suggest_thumbnail_frames template_from_thumbnail thumbnail_history undo_thumbnail update_thumbnail_template upload_font",
	"People, shows, moments and topic timelines":       "accept_creator_suggestion add_alias add_creator_channels analyze_channel analyze_creator compare_channels create_creator create_moment create_person delete_show_theme dismiss_creator_suggestion dissolve_creator distill_topic_to_wiki enqueue_speaker_turns enqueue_speakers enroll_voiceprint get_channel get_creator get_person get_show_cast get_show_theme get_speaker_reel get_speaker_turns get_timeline link_channel_to_creator link_moment link_person link_person_show link_show_videos_by_title link_speaker_person link_video_show list_channels list_creator_speakers list_creator_suggestions list_creators list_people list_show_notes list_show_themes list_speaker_tags list_topic_tags list_topic_windows list_voiceprints merge_people merge_speakers relabel_speakers remove_alias remove_creator_channels rename_creator save_show_theme search_moments search_people search_topics separate_channels split_by_speaker tag_person unlink_channel unlink_person_show unlink_speaker_person unlink_video_show update_creator_analysis update_person upsert_person upsert_topic wiki_moment_keep wiki_moment_move",
	"Captions, sound and background processing":        "align_transcript_words analyze_audio_markers cancel_download cancel_frame_jobs cancel_ml_job censor_recheck_exports censor_reexport check_export_censor check_transcript_quality clear_ml_queue delete_ml_job enqueue_audio_events enqueue_comment_classify enqueue_context_windows enqueue_download enqueue_missing enqueue_sound_events enqueue_speech_tone enqueue_transcribe get_audio_events get_audio_peaks get_export_download get_ml_job get_sound_events get_transcription_status get_video_speech_tone inspect_censor_lexicon inspect_transcript_word_timings list_ingest_jobs list_ml_jobs ml_runtime_health rediarize redo_audio redo_context redo_transcript redo_transcript_range release_parked_ml_jobs repair_transcript_words retry_ml_job rollback_transcript_range set_ml_job_priority update_censor_lexicon",
	"Review, scheduling and publication":               "ack_feedback add_youtube_video_to_playlist assign_project_to_slot authorize_youtube_upload_recovery batch_export claim_flag confirm_series create_feedback create_flag create_series create_youtube_playlist deactivate_youtube_account delete_youtube_video dismiss_flag dismiss_osint_flag edit_occurrence fill_occurrence find_open_slots get_activity get_cadence_rules get_calendar get_calendar_flags get_campaign get_collab_feed get_project_feedback get_series get_series_needs get_upload_quota get_youtube_analytics get_youtube_video_metadata list_campaigns list_feedback list_not_uploaded list_retry_requests list_series list_series_candidates list_unscheduled_approved list_youtube_comments list_youtube_playlists post_youtube_comment publish_export_to_youtube reply_feedback reply_youtube_comment reschedule_item resolve_feedback resolve_flag resolve_retry_request set_cadence_rules set_item_lock set_project_youtube_id set_related_video set_series_lock set_series_state set_slot_lock set_youtube_credentials skip_occurrence unassign_item unfill_occurrence update_series update_youtube_video update_youtube_video_visibility youtube_connect_url youtube_credential_status",
	"Wiki, show notes and shared work":                 "add_show_note_comment get_show_note join_show_note_room leave_show_note_room post_show_note_message propose_show_note_patch wait_show_note_events wiki_bulk_status wiki_delete wiki_diff wiki_get wiki_history wiki_list wiki_pages_for wiki_put wiki_restore wiki_search",
	"Archive operations and other tools":               "add_tag analyze_follows assert_commenter_link create_context_window create_grok_bot_webhook create_webhook current_time delete_channel delete_video delete_webhook follow_channel get_channel_comment_engagement get_channel_graph get_channel_neighborhood get_commenter get_osint_workflow get_video_comment_tone index_x_replies inspect_settings list_commenter_comments list_events list_follows list_osint_flags list_shorts_with_parents list_webhook_deliveries list_webhooks protect_channel protect_video redeliver_webhook refresh_video_metadata request_retry retry_download search_commenters search_comments set_agent_status set_project_parent set_video_automation_hold suggest_channel_links test_webhook unfollow_channel unwatch_commenter update_context_window update_settings update_webhook watch_commenter whoami",
}

// Ask the client for the same registered schema that an external assistant sees.
func productTools(t *testing.T) map[string]*mcpsdk.Tool {
	t.Helper()
	ctx := t.Context()
	a, b := mcpsdk.NewInMemoryTransports()
	server, err := newServer(nil).Connect(ctx, a, nil)
	require.NoError(t, err)
	defer server.Close()
	client, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "tool-index", Version: "1"}, nil).Connect(ctx, b, nil)
	require.NoError(t, err)
	defer client.Close()
	result := map[string]*mcpsdk.Tool{}
	for tool, err := range client.Tools(ctx, nil) {
		require.NoError(t, err)
		require.NotContains(t, result, tool.Name)
		result[tool.Name] = tool
	}
	require.NotEmpty(t, result)
	return result
}

type editorialLiveMarker struct{ plugin.Live }

func TestEditorialLiveToolBoundary(t *testing.T) {
	old := plugin.Current()
	t.Cleanup(func() { plugin.Reset(); plugin.Use(old) })
	plugin.Use(plugin.Set{Live: editorialLiveMarker{}})
	tools := productTools(t)
	for name := range editorial.Catalog {
		require.NotContains(t, tools, name)
	}
}

// Update with REWIND_UPDATE_TOOL_INDEX=1 go test -count=1 ./internal/mcp -run TestProductSkillToolIndex
func TestProductSkillToolIndex(t *testing.T) {
	registered := productTools(t)
	tools := maps.Clone(registered)
	groups := map[string][]string{}
	for label, names := range mediaTasks {
		for _, name := range strings.Fields(names) {
			if _, ok := tools[name]; !ok {
				t.Errorf("retired tool in mediaTasks %s", name)
			}
			groups[label] = append(groups[label], name)
			delete(tools, name)
		}
	}
	for name := range tools {
		spec, ok := editorial.Catalog[name]
		if !ok {
			t.Fatalf("classify %s in mediaTasks", name)
		}
		label := "Clipping / " + strings.ReplaceAll(spec.Group, "-", " ")
		if spec.Group == "models" {
			label = "Models and processing"
		}
		groups[label] = append(groups[label], name)
	}
	for name := range editorial.Catalog {
		if registered[name] == nil || registered[name].Description == "" {
			t.Errorf("missing tool %s", name)
		}
	}
	var b strings.Builder
	digest := sha256.New()
	fmt.Fprintln(&b, "# Rewind MCP tool finder\n\nStart with `get_clipping_workflow` or `get_shortform_workflow`. Check `tools/list` for complete schemas, units and permissions. Changes to assignments need a unique `operation_key`. Repeat the same request and key after a lost response.")
	for _, label := range slices.Sorted(maps.Keys(groups)) {
		fmt.Fprintf(&b, "\n## %s\n", label)
		slices.Sort(groups[label])
		for _, name := range groups[label] {
			tool := registered[name]
			raw, err := json.Marshal(tool.InputSchema)
			require.NoError(t, err)
			fmt.Fprintf(digest, "%s %s\n", name, raw)
			d := strings.Join(strings.Fields(tool.Description), " ")
			if spec, ok := editorial.Catalog[name]; ok {
				d = strings.TrimRight(spec.Summary, ".") + "."
			} else if i := strings.Index(d, ". "); i >= 0 {
				d = d[:i+1]
			}
			fmt.Fprintf(&b, "\n**`%s`** — %s\n", name, d)
			if spec, ok := editorial.Catalog[name]; ok {
				want, err := json.Marshal(EditorialOperationSchema(name, spec.Group))
				require.NoError(t, err)
				require.JSONEq(t, string(want), string(raw), name)
				var schema struct {
					Properties map[string]any `json:"properties"`
				}
				require.NoError(t, json.Unmarshal(raw, &schema))
				fmt.Fprintf(&b, "\n`POST /api/v1/%s/%s`", spec.Group, name)
				if spec.Write {
					fmt.Fprint(&b, " · write")
				}
				fmt.Fprintf(&b, "\n\nFields include `%s`.\n", strings.Join(slices.Sorted(maps.Keys(schema.Properties)), "`, `"))
			}
		}
	}
	fmt.Fprintf(&b, "\n<!-- Registered input schema digest %x -->\n", digest.Sum(nil))
	path := filepath.Join("..", "..", ".agents", "skills", "rewind-clip", "references", "mcp-tools.md")
	if os.Getenv("REWIND_UPDATE_TOOL_INDEX") == "1" {
		if err := os.WriteFile(path, []byte(b.String()), 0644); err != nil {
			t.Fatal(err)
		}
	}
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(doc), "\r\n", "\n") != b.String() {
		t.Fatal("MCP inventory changed. Regenerate with REWIND_UPDATE_TOOL_INDEX=1 and review the diff.")
	}
}
