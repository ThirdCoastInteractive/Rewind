package templates

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestWordRepairPostsFilterSignals(t *testing.T) {
	restore := WordRollbackConfirmPost("video", "saved", "snapshot:digest")
	if !strings.Contains(restore, "confirm=1&job_id=saved&state_hash=snapshot:digest") || !strings.Contains(restore, "retry:'never'") {
		t.Fatal(restore)
	}
	redo := wordRedoPreviewPost("video")
	confirm := WordRedoConfirmPost("video", "digest")
	for _, expr := range []string{redo, confirm, wordAlignPost("video"), wordRollbackPreviewPost("video"), restore, transcriptQualityGet("video"), adminAlignMissingPost(), adminAlignQueuePost("video", false)} {
		if strings.Contains(expr, "confirm(") || !strings.Contains(expr, "filterSignals") {
			t.Fatalf("post %q", expr)
		}
	}
	if !strings.Contains(redo, "wordFrom|wordTo|wordInstructions") || strings.Contains(redo, "confirm=1") {
		t.Fatal(redo)
	}
	if !strings.Contains(confirm, "confirm=1&preview=digest") || !strings.Contains(confirm, "wordFrom|wordTo|wordInstructions") {
		t.Fatal(confirm)
	}
	if !strings.Contains(adminAlignMissingPost(), "align_confirm:false") || !strings.Contains(adminAlignQueuePost("", true), "align_confirm:true") {
		t.Fatal("align missing must count before it queues")
	}
	if !strings.Contains(transcriptQualityGet("video"), "/transcript-quality?render=1") || strings.Contains(transcriptQualityGet("video"), "/live") {
		t.Fatal("quality check must not open a second stream")
	}
	tone := workflowPost("video", mlWorkflowButton{Kind: "comment-tone"})
	if !strings.Contains(tone, "kind=comment-tone") || !strings.Contains(tone, "filterSignals:{exclude:/.*/}") {
		t.Fatal(tone)
	}
	if strings.Contains(workflowPost("video", mlWorkflowButton{Kind: "captions"}), "filterSignals") {
		t.Fatal("existing caption post should stay a bare post")
	}
}

func TestWordRepairPreviewIsASecondPost(t *testing.T) {
	var out bytes.Buffer
	if err := WordRepairPreview("Replace 1:00–2:00.", WordRedoConfirmPost("vid", "digest"), "Replace this range").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, `id="video-processing-notice"`) || !strings.Contains(html, "confirm=1") || !strings.Contains(html, "filterSignals") || strings.Contains(html, "confirm(") {
		t.Fatal(html)
	}
	out.Reset()
	if err := AdminWordAlignPreview("The check listed 1735 video(s); 1735 need word times. Alignment is not queued yet.", true, "", true, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html = out.String()
	if !strings.Contains(html, `id="word-align-preview"`) || !strings.Contains(html, "align_confirm:true") || !strings.Contains(html, "1735") || strings.Contains(html, "confirm(") {
		t.Fatal(html)
	}
	out.Reset()
	if err := AdminWordAlignPreview("The check listed 0 video(s); 0 need word times.", false, "", true, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Queue archive repairs") {
		t.Fatal(out.String())
	}
}

func TestWordRepairTemplSource(t *testing.T) {
	raw, err := os.ReadFile("video_processing.templ")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, `id="video-word-times"`)
	end := strings.Index(text, `id="generated-advanced"`)
	if start < 0 || end < start {
		t.Fatal("word times block missing")
	}
	section := text[start:end]
	for _, want := range []string{"Align word times", "Redo this range", "Roll back", "wordFrom", "wordTo", "wordInstructions", "video-transcript-quality", "wordAlignPost", "video-word-repair"} {
		if !strings.Contains(section, want) {
			t.Errorf("missing %q", want)
		}
	}
	helpers, err := os.ReadFile("word_repair_ui.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(helpers), "filterSignals") {
		t.Error("word repair posts must filter signals")
	}
	if strings.Contains(section, "confirm(") || strings.Contains(section, "/live") {
		t.Fatal("word times block must not confirm or open a stream")
	}
	admin, err := os.ReadFile("admin_transcription_backfill.templ")
	if err != nil {
		t.Fatal(err)
	}
	page := string(admin)
	for _, want := range []string{"Check word timings", "word-align-preview", "Queue archive repairs", "adminAlignMissingPost"} {
		if !strings.Contains(page, want) {
			t.Errorf("admin page missing %q", want)
		}
	}
	if strings.Contains(page, "confirm(") {
		t.Fatal("admin word timings must not use window.confirm")
	}
}

func TestToneStages(t *testing.T) {
	rows := mlWorkflowButtons(GeneratedAssets{}, []*db.MlJob{{Kind: "comment_classify", Status: "succeeded"}, {Kind: "speech_tone", Status: "queued"}}, nil)
	got := map[string]mlWorkflowButton{}
	for _, row := range rows {
		got[row.Kind] = row
	}
	comment, ok := got["comment-tone"]
	if !ok || comment.Label != "Comment tone" || comment.State != "ready" || !strings.Contains(comment.Help, "dossiers") {
		t.Fatalf("comment tone %+v", comment)
	}
	speech := got["speech-tone"]
	if speech.Label != "Speech tone" || speech.State != "queued" || !speech.Disabled {
		t.Fatalf("speech tone %+v", speech)
	}
	blocked := mlWorkflowButtons(GeneratedAssets{}, nil, nil)
	for _, row := range blocked {
		if row.Kind == "speech-tone" && (row.State != "blocked" || !row.Disabled) {
			t.Fatalf("speech tone without captions %+v", row)
		}
	}
}

func TestTimingConfirmationPinsPreviewScope(t *testing.T) {
	const id = "12345678-1234-1234-1234-123456789abc"
	expr := adminAlignQueuePost(id, false)
	if !strings.Contains(expr, id) || !strings.Contains(expr, "all_missing:false") || strings.Contains(expr, "$timing") || !strings.Contains(expr, "retry:'never'") {
		t.Fatal(expr)
	}
	if !strings.Contains(adminAlignQueuePost("", true), "all_missing:true") {
		t.Fatal("archive scope missing")
	}
}
