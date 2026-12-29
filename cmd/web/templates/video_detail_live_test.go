package templates

import (
	"bytes"
	"context"
	"html"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/videoinfo"
)

func TestVideoDetailContextWindowDoesNotPollWhileHidden(t *testing.T) {
	var out bytes.Buffer
	if err := VideoDetailContent(VideoDetail{ID: "fixture"}, nil, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	page := html.UnescapeString(out.String())
	if strings.Contains(page, "data-on-interval") {
		t.Fatal("watch page still polls on an interval")
	}
	if !strings.Contains(page, `openWhenHidden: false`) || !strings.Contains(page, `/api/videos/fixture/live`) {
		t.Fatal("missing shared-hub subscription that closes while hidden")
	}
	contextFetch := `if (!document.hidden && $videoPanelTab == 'context') @get('/api/videos/fixture/context-windows?render=1&q=' + encodeURIComponent($contextLiveQuery)`
	if !strings.Contains(page, contextFetch) {
		t.Fatal("context refresh can run while the document is hidden")
	}
}

func TestShowFormSitsUnderMediaStreams(t *testing.T) {
	video := VideoDetail{
		ID:    "video-1",
		Title: "Episode",
		Info:  videoinfo.VideoInfo{Uploader: "Kino Casino", UploadDate: "20261024"},
		ProbeInfo: &videoinfo.ProbeInfo{Streams: []videoinfo.ProbeStream{{
			CodecType: "video", CodecName: "h264",
		}}},
		Show: VideoShowForm{Loaded: true, Links: []VideoShowLink{{ID: "show-1", Name: "Kino Casino", Source: "manual"}}},
	}
	var title bytes.Buffer
	if err := videoMetadataCard(video).Render(context.Background(), &title); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(title.String(), `id="video-shows"`) {
		t.Fatal("show editor still sits under the title")
	}
	var notes bytes.Buffer
	if err := videoNotes(video).Render(context.Background(), &notes); err != nil {
		t.Fatal(err)
	}
	body := notes.String()
	streams := strings.Index(body, "MEDIA STREAMS")
	shows := strings.Index(body, `id="video-shows"`)
	if streams < 0 || shows < 0 || shows < streams {
		t.Fatalf("show editor should follow media streams, streams=%d shows=%d", streams, shows)
	}
}

func TestFindPeopleCollapsesAndShowsFaces(t *testing.T) {
	video := VideoDetail{
		ID:              "video-1",
		FaceIndexStatus: "succeeded",
		FacePeople: []FacePersonLink{{
			ID: "person-1", Name: "Unnamed person", FaceID: "face-1",
		}},
	}
	var out bytes.Buffer
	if err := videoFaceIndexControl(video).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	body := html.UnescapeString(out.String())
	if !findPeopleOpen(body, false) {
		t.Fatalf("finished face list should be a closed disclosure: %s", body)
	}
	if !strings.Contains(body, "1 person") || !strings.Contains(body, `src="/api/faces/face-1/preview"`) || !strings.Contains(body, "Unnamed person") {
		t.Fatalf("face list missing the crop or the person link: %s", body)
	}
	scanning := video
	scanning.FaceIndexStatus = "processing"
	out.Reset()
	if err := videoFaceIndexControl(scanning).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if !findPeopleOpen(out.String(), true) {
		t.Fatal("an in-progress scan should start open")
	}
}

func findPeopleOpen(page string, want bool) bool {
	i := strings.Index(page, `id="find-people"`)
	if i < 0 {
		return false
	}
	end := strings.Index(page[i:], ">")
	if end < 0 {
		return false
	}
	open := strings.Contains(page[i:i+end], " open")
	return open == want
}

func TestVideoJobsLiveSubscriptionReplacesInterval(t *testing.T) {
	var out bytes.Buffer
	if err := videoJobsCard(VideoDetail{ID: "fixture"}).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	page := html.UnescapeString(out.String())
	if strings.Contains(page, "duration.5s") || strings.Contains(page, "data-on-interval") {
		t.Fatal("job list still polls every 5 seconds")
	}
	if strings.Contains(page, `data-effect="if (!document.hidden`) {
		t.Fatal("job refresh request is still inside a reactive effect")
	}
	if !strings.Contains(page, `data-on-signal-patch-filter="{include: /^videoJobsTick$/}"`) || !strings.Contains(page, `!document.hidden && $videoJobsTick &&`) || !strings.Contains(page, `watch-panel-processing`) {
		t.Fatal("job refresh is not limited to a visible processing panel")
	}
}
