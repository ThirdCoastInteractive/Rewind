package video_api

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestGeneratedPanelIncludesToneStages(t *testing.T) {
	var out bytes.Buffer
	jobs := []*db.MlJob{{Kind: plugin.KindSpeechTone, Status: "failed", LastError: "The tone worker stopped."}}
	if err := templates.VideoProcessing("video", jobs, nil, templates.GeneratedAssets{HasTranscript: true}).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"Comment tone", "Speech tone", "video-workflow-comment-tone", "video-workflow-speech-tone", "Retry speech tone", "kind=speech-tone"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "kind=comment-tone") {
		t.Fatal("routine comment analysis should not offer a manual button")
	}
}

func TestToneWorkflowKinds(t *testing.T) {
	if workflowKind("comment-tone") != plugin.KindClassify || workflowLabel("comment-tone") != "Comment tone" {
		t.Fatal("comment tone is not wired to comment_classify")
	}
	if workflowKind("speech-tone") != plugin.KindSpeechTone || workflowLabel("speech-tone") != "Speech tone" {
		t.Fatal("speech tone is not wired to speech_tone")
	}
}

func TestAlignPreviewDoesNotQueueOnTheFirstPost(t *testing.T) {
	videos := make([]transcription.BackfillItem, 1735)
	for i := range videos {
		videos[i] = transcription.BackfillItem{Status: "needs_word_timings"}
	}
	msg, offer := alignPreview(transcription.BackfillResult{Videos: videos}, false)
	if !offer || !strings.Contains(msg, "1735 videos need word timings") {
		t.Fatalf("preview = %q offer=%t", msg, offer)
	}
	done, offer := alignPreview(transcription.BackfillResult{Videos: []transcription.BackfillItem{{Status: "queued"}, {Status: "error"}}}, true)
	if offer || !strings.Contains(done, "Queued word-time alignment for 1") || !strings.Contains(done, "1 could not be queued") {
		t.Fatalf("execute = %q offer=%t", done, offer)
	}
}

func TestRedoRangePlan(t *testing.T) {
	duration := int32(7200)
	video := &db.Video{ID: pgtype.UUID{Valid: true}, Media: "file", DurationSeconds: &duration}
	start, end, msg := redoRangePlan("00:01:00", "00:02:00", "", video)
	if msg != "" || start != 60 || end != 120 {
		t.Fatalf("clock range %v %v %q", start, end, msg)
	}
	if _, _, msg = redoRangePlan("10", "3611", "", video); msg != "span is longer than 3600 seconds" {
		t.Fatal(msg)
	}
	if _, _, msg = redoRangePlan("0", "3600", "", video); msg != "" {
		t.Fatal(msg)
	}
	if _, _, msg = redoRangePlan("20", "10", "", video); msg != "end must be greater than start" {
		t.Fatal(msg)
	}
	if _, _, msg = redoRangePlan("7000", "7300", "", video); msg != "end is outside the video duration" {
		t.Fatal(msg)
	}
	if _, _, msg = redoRangePlan("", "10", "", video); !strings.Contains(msg, "HH:MM:SS") {
		t.Fatal(msg)
	}
	if _, _, msg = redoRangePlan("1", "2", strings.Repeat("a", 4001), video); msg != "instructions must be at most 4000 bytes" {
		t.Fatal(msg)
	}
	if _, _, msg = redoRangePlan("1", "2", "", &db.Video{ID: pgtype.UUID{Valid: true}, Media: "metadata", DurationSeconds: &duration}); msg != "video not found" {
		t.Fatal(msg)
	}
}

func TestFormatTranscriptQuality(t *testing.T) {
	if got := formatTranscriptQuality(transcription.Quality{Flag: "ok"}, 0); got != "" {
		t.Fatal(got)
	}
	got := formatTranscriptQuality(transcription.Quality{Flag: "caption_slivers"}, 2)
	if !strings.Contains(got, "Caption slivers") || !strings.Contains(got, "2 stored word times") {
		t.Fatal(got)
	}
	if got = formatTranscriptQuality(transcription.Quality{Flag: "low_coverage"}, 1); !strings.Contains(got, "Low coverage") || !strings.Contains(got, "1 stored word time fails") {
		t.Fatal(got)
	}
	start, end := 1.0, 1.0
	raw := []byte(`[{"start":0,"end":2,"text":"hi","words":[{"text":"hi","start":1,"end":1}]}]`)
	if invalidTranscriptWords(raw) != 1 {
		t.Fatalf("invalid=%d", invalidTranscriptWords(raw))
	}
	okStart, okEnd := 0.2, 0.4
	word := censor.RichWord{Text: "hi", Start: &okStart, End: &okEnd}
	if !censor.WordValid(word, 0, 2) {
		t.Fatal("expected a timed word to pass")
	}
	word.Start, word.End = &start, &end
	if censor.WordValid(word, 0, 2) {
		t.Fatal("expected a zero-length word to fail")
	}
}

func TestAlignScopeIsExplicit(t *testing.T) {
	const id = "12345678-1234-1234-1234-123456789abc"
	for _, tc := range []struct {
		video      string
		all, valid bool
	}{{"", false, false}, {id, true, false}, {id, false, true}, {"", true, true}} {
		_, err := transcription.ParseBackfillTarget(tc.video, tc.all)
		if (err == nil) != tc.valid {
			t.Errorf("scope %q %v: %v", tc.video, tc.all, err)
		}
	}
	msg, offer := alignPreview(transcription.BackfillResult{Videos: []transcription.BackfillItem{{Status: "no_transcript"}, {Status: "automation_hold"}}}, false)
	if offer || strings.Contains(msg, "Checked 2") {
		t.Fatalf("ineligible videos: %q", msg)
	}
}
