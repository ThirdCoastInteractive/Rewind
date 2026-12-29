package templates

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/videoinfo"
)

func TestChaptersMissingUsesInfoAndDescription(t *testing.T) {
	if !chaptersMissing(VideoDetail{}) {
		t.Fatal("a video with no chapter list should offer suggestions")
	}
	info, err := videoinfo.NewVideoInfo([]byte(`{"chapters":[{"title":"Intro","start_time":0}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if chaptersMissing(VideoDetail{Info: info}) {
		t.Fatal("yt-dlp chapters are not missing")
	}
	if chaptersMissing(VideoDetail{Description: "0:00 Cold open\n1:12 Guest"}) {
		t.Fatal("description chapter lines are not missing")
	}
	if !chaptersMissing(VideoDetail{Description: "See 1:12 for the joke."}) {
		t.Fatal("a timestamp mentioned mid-sentence is not a chapter list")
	}
}

func TestDetectLayoutFirstPaintHasNoCrops(t *testing.T) {
	var buf bytes.Buffer
	if err := DetectLayoutControls("video-1").Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	for _, want := range []string{
		`id="source-layout-preview"`,
		`/api/videos/video-1/source-layout/detect`,
		`filterSignals:{include:/^$/}`,
		"Detect layout",
		"videoPlayer",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "Not saved") || strings.Contains(body, "window.confirm") || strings.Contains(body, "left:") {
		t.Fatalf("crops or a confirm are in the first paint: %s", body)
	}
}

func TestSourceLayoutPreviewShowsCropsUnsaved(t *testing.T) {
	view := SourceLayoutPreviewView{
		Timestamp: 65,
		Confident: true,
		Crops: []LayoutCropView{
			{Name: "screen", X: 0, Y: 0, W: 1, H: 0.62},
			{Name: "host", X: 0.7, Y: 0.7, W: 0.28, H: 0.28},
		},
	}
	var buf bytes.Buffer
	if err := SourceLayoutPreview(view).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	for _, want := range []string{`id="source-layout-preview"`, "Screen", "Host", "Not saved", "1:05", "left:70.00%", "width:100.00%"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "<form") || strings.Contains(body, "source-layout/clear") {
		t.Fatalf("preview offers a save: %s", body)
	}
}

func TestSuggestSegmentsListIsNotInTheFirstPaint(t *testing.T) {
	var first bytes.Buffer
	if err := VideoChaptersPanel("video-1", true).Render(context.Background(), &first); err != nil {
		t.Fatal(err)
	}
	body := first.String()
	for _, want := range []string{
		`id="video-chapters-panel"`,
		`/api/videos/video-1/show-segments/suggest`,
		`filterSignals:{include:/^$/}`,
		"Suggest segments",
		"SponsorBlock",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
	for _, absent := range []string{"Talk", "Music", "Lyrics", "Credits", "Ad read", "<ul", "window.confirm"} {
		if strings.Contains(body, absent) {
			t.Fatalf("first paint contains %q: %s", absent, body)
		}
	}
	var hidden bytes.Buffer
	if err := VideoChaptersPanel("video-1", false).Render(context.Background(), &hidden); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(hidden.String(), "Suggest segments") {
		t.Fatalf("button shows when chapters exist: %s", hidden.String())
	}
}

func TestSuggestSegmentsMorphListsKinds(t *testing.T) {
	items := []SegmentSuggestion{
		{Start: 0, End: 12, Kind: "ad_read"},
		{Start: 12, End: 40, Kind: "music"},
		{Start: 40, End: 55, Kind: "lyrics"},
		{Start: 55, End: 90, Kind: "talk"},
		{Start: 90, End: 100, Kind: "credits"},
	}
	var buf bytes.Buffer
	if err := VideoChaptersPanelResult("video-1", items, "").Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	for _, want := range []string{"Ad read", "Music", "Lyrics", "Talk", "Credits", "Nothing is cut or rendered.", `id="video-chapters-panel"`, "window.seekToTime(0)"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "CREATE CLIP") || strings.Contains(body, "/export") {
		t.Fatalf("suggestion offers a cut or render: %s", body)
	}
}

func TestVideoDetailTemplWiresSuggestions(t *testing.T) {
	raw, err := os.ReadFile("video_detail.templ")
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, want := range []string{
		"@DetectLayoutControls(video.ID)",
		"@VideoChaptersPanel(video.ID, chaptersMissing(video))",
		`action={ "/api/videos/" + video.ID + "/source-layout/clear" }`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("video_detail.templ missing %s", want)
		}
	}
	if strings.Count(body, "confirm(") != 2 {
		t.Fatalf("confirm count = %d, want the layout clear and redownload confirms", strings.Count(body, "confirm("))
	}
	if !strings.Contains(body, "/api/videos/delete-preview") || !strings.Contains(body, "Delete video") || !strings.Contains(body, "Delete recording") {
		t.Fatal("video page does not open the shared delete dialog")
	}
	if strings.Contains(body, "delete_disk") || strings.Contains(body, "DELETE CONTENT ON DISK") {
		t.Fatal("video page still has the old disk checkbox")
	}
}
