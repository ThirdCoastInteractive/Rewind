package templates

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/net/html"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func processingNodes(n *html.Node, predicate func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	if predicate(n) {
		out = append(out, n)
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		out = append(out, processingNodes(child, predicate)...)
	}
	return out
}

func processingAttr(n *html.Node, key string) string {
	for _, attr := range n.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func processingNodeText(n *html.Node) string {
	var out strings.Builder
	for _, node := range processingNodes(n, func(node *html.Node) bool { return node.Type == html.TextNode }) {
		out.WriteString(node.Data)
	}
	return out.String()
}

func TestProcessingShowsStatusWithoutRoutineButtons(t *testing.T) {
	for _, state := range []string{"missing", "queued", "processing", "succeeded", "failed"} {
		t.Run(state, func(t *testing.T) {
			assets := GeneratedAssets{
				HasTranscript:         true,
				SpeakersOn:            true,
				SoundEventsOn:         true,
				ClipJudgmentOn:        true,
				HasSpeakers:           true,
				VoiceProfilesEligible: true,
				Windows:               4,
			}
			if state == "missing" || state == "failed" {
				assets.Windows = 0
			}
			var jobs []*db.MlJob
			if state != "missing" {
				for _, kind := range []string{
					"transcribe", "audio_events", "diarize", "voice_match",
					"context_windows", "refine_boundaries", "clip_judgment",
					"speech_tone", "face_index",
				} {
					jobs = append(jobs, &db.MlJob{Kind: kind, Status: state})
				}
			}
			if state == "succeeded" {
				assets.Windows = 4
				assets.ShortCount = 2
				assets.RefinedShortCount = 2
				assets.HasSpeakers = true
				assets.HasVoiceMatch = true
				assets.VoiceMatchCount = 2
				assets.HasSoundEvents = true
				assets.ClipJudgmentCount = 2
				assets.SpeechScoreCount = 10
				assets.HasFaces = true
				assets.FaceCount = 5
			}
			var out bytes.Buffer
			if err := VideoProcessing("fixture", jobs, nil, assets).Render(context.Background(), &out); err != nil {
				t.Fatal(err)
			}
			document, err := html.Parse(strings.NewReader(out.String()))
			if err != nil {
				t.Fatal(err)
			}
			rows := processingNodes(document, func(n *html.Node) bool { return n.Data == "li" && processingAttr(n, "data-workflow") != "" })
			if len(rows) != 10 {
				t.Fatalf("got %d workflow stages", len(rows))
			}
			seen := map[string]bool{}
			for _, row := range rows {
				seen[processingAttr(row, "data-workflow")] = true
			}
			for _, kind := range []string{"captions", "events", "speakers", "voice-match", "context", "boundaries", "clip-judgment", "speech-tone", "comment-tone", "faces"} {
				if !seen[kind] {
					t.Fatalf("missing workflow %q", kind)
				}
			}
			for _, row := range rows {
				statuses := processingNodes(row, func(n *html.Node) bool { return processingAttr(n, "data-workflow-status") != "" })
				if len(statuses) != 1 || statuses[0].Data != "span" {
					t.Fatalf("status must be plain text: %s", processingNodeText(row))
				}
				isFailed := processingAttr(statuses[0], "data-workflow-status") == "failed"
				buttons := processingNodes(row, func(n *html.Node) bool { return n.Data == "button" })
				if !isFailed && len(buttons) > 0 {
					t.Fatalf("routine action escaped tools: %s", processingNodeText(row))
				}
				if isFailed && (len(buttons) != 1 || !strings.HasPrefix(strings.TrimSpace(processingNodeText(buttons[0])), "Retry ")) {
					t.Fatalf("failure needs one repair action: %s", processingNodeText(row))
				}
			}
			advanced := processingNodes(document, func(n *html.Node) bool { return processingAttr(n, "id") == "generated-advanced" })
			if len(advanced) != 1 || advanced[0].Data != "details" || processingAttr(advanced[0], "open") != "" {
				t.Fatal("processing tools must be collapsed")
			}
		})
	}
}

func TestMediaAssetRowsKeepStatusOutsideActions(t *testing.T) {
	video := VideoDetail{ID: "fixture", AssetStates: map[string]string{"thumbnail": "ready", "preview": "ready"}, ActiveRegenScopes: map[string]bool{"seek": true}}
	var out bytes.Buffer
	if err := videoRegenButtons(video).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	document, err := html.Parse(strings.NewReader(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	rows := processingNodes(document, func(n *html.Node) bool { return n.Data == "tr" && processingAttr(n, "data-asset") != "" })
	fileRows := map[string]int{}
	for _, row := range rows {
		fileRows[processingAttr(row, "data-asset")]++
	}
	for _, scope := range ingest.AssetScopes {
		want := 0
		if scope.PresenceFile != "" {
			want = 1
		}
		if fileRows[scope.Name] != want {
			t.Errorf("scope %s has %d rows, want %d", scope.Name, fileRows[scope.Name], want)
		}
	}
	for _, row := range rows {
		buttons := processingNodes(row, func(n *html.Node) bool { return n.Data == "button" })
		if len(buttons) != 1 {
			t.Fatalf("asset actions=%d", len(buttons))
		}
		if !strings.Contains(processingAttr(buttons[0], "class"), "w-24 sm:w-28") {
			t.Fatal("asset action width varies")
		}
		status := processingNodes(row, func(n *html.Node) bool { return processingAttr(n, "data-asset-status") != "" })
		if len(status) != 1 || status[0].Data != "span" {
			t.Fatal("asset status should be plain text")
		}
		if strings.Contains(processingNodeText(buttons[0]), processingNodeText(status[0])) {
			t.Fatal("asset status leaks into action")
		}
	}
	all := processingNodes(document, func(n *html.Node) bool {
		return n.Data == "button" && strings.Contains(processingAttr(n, "data-on:click"), "regenerate-assets?render=1')")
	})
	if len(all) != 1 {
		t.Fatalf("all-media action repeated%d", len(all))
	}
	if strings.Contains(out.String(), "scope=captions") {
		t.Fatal("captions action duplicated in media assets")
	}
}

func TestWorkflowCatalogFeedsProcessingQueue(t *testing.T) {
	opts := mlKindFilterOptions()
	var jobs []*db.ListRecentMLJobsRow
	for i, workflow := range plugin.MLWorkflows {
		id := pgtype.UUID{Bytes: [16]byte{byte(i + 1)}, Valid: true}
		jobs = append(jobs, &db.ListRecentMLJobsRow{ID: id, VideoID: id, Kind: workflow.Kind, Status: "processing", VideoTitle: workflow.Kind})
	}
	var out bytes.Buffer
	if err := MLJobsList(jobs, nil, "", false, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	doc, err := html.Parse(&out)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]int{}
	for _, row := range processingNodes(doc, func(n *html.Node) bool { return n.Data == "article" }) {
		rows[processingAttr(row, "id")]++
	}
	for i, workflow := range plugin.MLWorkflows {
		count := 0
		for _, option := range opts {
			if option.Value == workflow.Kind && option.Label == workflow.Label {
				count++
			}
		}
		want := 1
		if workflow.Hidden {
			want = 0
		}
		if got := rows["ml-job-"+jobs[i].ID.String()]; got != want || count != want {
			t.Errorf("%s: got %d rows and %d filters, want %d of each", workflow.Kind, got, count, want)
		}
	}
}

func TestBothQueueViewsUseReturnedActions(t *testing.T) {
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	for _, allowed := range [][]string{{"resume", "retry", "cancel"}, {"cancel"}} {
		row := &db.ListRecentMLJobsRow{ID: id, Kind: "audio_events", Status: "paused", AllowedActions: allowed}
		videoJob := &db.MlJob{ID: id, Kind: row.Kind, Status: row.Status}
		for _, view := range []templ.Component{MLJobPageCard(row), mlJobCard(videoJob, allowed)} {
			var out bytes.Buffer
			if err := view.Render(context.Background(), &out); err != nil {
				t.Fatal(err)
			}
			for _, a := range []struct{ id, label string }{{"resume", "Resume"}, {"retry", "Retry"}, {"cancel", "Cancel"}} {
				if got := strings.Contains(out.String(), ">"+a.label+"</button>"); got != slices.Contains(allowed, a.id) {
					t.Errorf("%v: %s visible=%t", allowed, a.label, got)
				}
			}
		}
	}
}
