package templates

import (
	"context"
	"fmt"
	"html"
	"io"
	"strings"

	"github.com/a-h/templ"
)

const wordRepairSignalFilter = "{retry:'never',filterSignals:{include:/^(wordFrom|wordTo|wordInstructions)$/}}"

func wordRepairSignals() string {
	return "{wordFrom:'', wordTo:'', wordInstructions:''}"
}

func wordQualitySignals() string {
	return "{videoTranscriptQuality:''}"
}

func wordAlignPost(videoID string) string {
	return fmt.Sprintf("@post('/api/videos/%s/word-align?render=1', {filterSignals:{exclude:/.*/}})", videoID)
}

func wordRedoPreviewPost(videoID string) string {
	return fmt.Sprintf("@post('/api/videos/%s/transcript-redo?render=1', %s)", videoID, wordRepairSignalFilter)
}

// WordRedoConfirmPost is the second post. It sends only the range form.
func WordRedoConfirmPost(videoID, preview string) string {
	return fmt.Sprintf("@post('/api/videos/%s/transcript-redo?render=1&confirm=1&preview=%s', %s)", videoID, preview, wordRepairSignalFilter)
}

func wordRollbackPreviewPost(videoID string) string {
	return fmt.Sprintf("@post('/api/videos/%s/transcript-rollback?render=1', {filterSignals:{exclude:/.*/}})", videoID)
}

// WordRollbackConfirmPost is the second post. It sends no page signals.
func WordRollbackConfirmPost(videoID, jobID, stateHash string) string {
	return fmt.Sprintf("@post('/api/videos/%s/transcript-rollback?render=1&confirm=1&job_id=%s&state_hash=%s', {retry:'never',filterSignals:{exclude:/.*/}})", videoID, jobID, stateHash)
}

func transcriptQualityGet(videoID string) string {
	return fmt.Sprintf("@get('/api/videos/%s/transcript-quality?render=1', {filterSignals:{exclude:/.*/}})", videoID)
}

func workflowPost(videoID string, item mlWorkflowButton) string {
	url := fmt.Sprintf("/api/videos/%s/workflows?render=1&kind=%s", videoID, item.Kind)
	if item.Kind == "comment-tone" || item.Kind == "speech-tone" {
		return fmt.Sprintf("@post('%s', {filterSignals:{exclude:/.*/}})", url)
	}
	return fmt.Sprintf("@post('%s')", url)
}

// Confirm the specific scope returned by the server. Never infer archive scope
// from an empty field, or read a mutable form to decide what to queue.
func adminAlignQueuePost(videoID string, all bool) string {
	return fmt.Sprintf(`@post('/admin/transcription-backfill/align', {filterSignals:{include:/^$/},retry:'never',payload:{video_id:%q,all_missing:%t,align_confirm:true}})`, videoID, all)
}

func adminAlignMissingPost() string {
	return `@post('/admin/transcription-backfill/align', {filterSignals:{include:/^$/},retry:'never',payload:{video_id:$timingScope === 'archive' ? '' : $timingVideo.trim(),all_missing:$timingScope === 'archive',align_confirm:false}})`
}

// WordRepairPreview replaces #video-processing-notice. confirmPost empty is a message only.
func WordRepairPreview(message, confirmPost, confirmLabel string) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		var b strings.Builder
		b.WriteString(`<div id="video-processing-notice" role="status" class="text-xs my-2"><p>`)
		b.WriteString(html.EscapeString(message))
		b.WriteString(`</p>`)
		if strings.TrimSpace(confirmPost) != "" && strings.TrimSpace(confirmLabel) != "" {
			b.WriteString(`<button type="button" class="btn-primary btn-sm mt-2" data-on:click="`)
			b.WriteString(html.EscapeString(confirmPost))
			b.WriteString(`">`)
			b.WriteString(html.EscapeString(confirmLabel))
			b.WriteString(`</button>`)
		}
		b.WriteString(`</div>`)
		_, err := io.WriteString(w, b.String())
		return err
	})
}
