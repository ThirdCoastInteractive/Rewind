package templates

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchReviewQueue(t *testing.T) {
	item := StitchReviewItem{
		ID: "11111111-1111-1111-1111-111111111111", Title: "Needs a person", Owner: "agent",
		Description: "The bit about the casino.", When: "Marked Nov 2, 15:04 UTC",
		Tags: []string{"casino", "bit"}, Playlist: "Late night",
		Chapters: []StitchReviewChapter{{Clock: "0:00", Title: "Open"}, {Clock: "1:15", Title: "The bit"}},
		Note:     "Trim the cold open.",
		Revision: 41,
		Moments: []StitchReviewMoment{
			{Kind: "Marker", Clock: "0:12", Label: "joke dies", StartUS: 12_000_000, Index: 0},
			{Kind: "Section", Clock: "1:02–1:18", Label: "recut this", StartUS: 62_000_000, Index: 1},
		},
		VideoURL: "/api/stitch/job/download", PosterURL: "/api/stitch/job/poster",
		Href: "/stitch/11111111-1111-1111-1111-111111111111", Portrait: true, Index: 1, Total: 8,
	}
	body := renderStitchReview(t, StitchReviewBoard(StitchReviewView{Item: &item, UploadCount: 2}))
	for _, want := range []string{
		"2 of 8",
		"Needs a person",
		"The bit about the casino.",
		"casino",
		"Late night",
		"1:15",
		"The bit",
		"Trim the cold open.",
		`class="stitch-review-player is-portrait"`,
		`preload="metadata"`,
		`src="/api/stitch/job/download"`,
		`poster="/api/stitch/job/poster"`,
		`/review/queue?n=0`,
		`/review/queue?n=2`,
		"/api/stitch/projects/11111111-1111-1111-1111-111111111111/ready-for-upload",
		">Approve</button>",
		"/api/stitch/projects/11111111-1111-1111-1111-111111111111/review-drop",
		`aria-label="Drop Needs a person"`,
		`title="Archive this project. Do not fix it."`,
		">Drop</button>",
		"/api/stitch/projects/11111111-1111-1111-1111-111111111111/review-note",
		`name="note"`,
		`name="n"`,
		`value="1"`,
		">Send back with feedback</button>",
		"Current export",
		"Revision 41",
		"Add marker",
		"Add section",
		"Set in",
		"joke dies",
		"1:02–1:18",
		"data-review-seek=\"12000000\"",
		"/api/stitch/projects/11111111-1111-1111-1111-111111111111/review-marks",
		"2 approved",
		`href="/review/approved"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("queue missing %s\n%s", want, body)
		}
	}
	if strings.Contains(body, "/review-return") || strings.Contains(body, ">Not yet</button>") || strings.Contains(body, "data-live-preview") {
		t.Fatal("queue still offers send-back without a note, or mounts a live preview over the export")
	}
	empty := renderStitchReview(t, StitchReviewBoard(StitchReviewView{}))
	if !strings.Contains(empty, "Nothing is waiting for review.") {
		t.Fatal("empty queue is missing its message")
	}
	if strings.Contains(empty, "ready-for-upload") || strings.Contains(empty, "review-drop") || strings.Contains(empty, "<video") {
		t.Fatal("empty queue still offers a player")
	}
	bare := StitchReviewItem{
		ID: "33333333-3333-3333-3333-333333333333", Title: "No export", Description: "No description yet.",
		DescriptionEmpty: true, Index: 0, Total: 1,
	}
	one := renderStitchReview(t, StitchReviewBoard(StitchReviewView{Item: &bare, UploadCount: 1}))
	if !strings.Contains(one, "No preview for this project.") || !strings.Contains(one, "No description yet.") || !strings.Contains(one, "is-empty") || !strings.Contains(one, "No moments yet.") || !strings.Contains(one, "Revision 0") || !strings.Contains(one, "No rendered thumbnail selected.") {
		t.Fatal("missing preview or description")
	}
	if strings.Contains(one, "This cover changed.") {
		t.Fatal("a new cut is not a cover check")
	}
	covered := bare
	covered.ThumbnailURL = "/stitch/thumbnails/33333333-3333-3333-3333-333333333333/preview.jpg"
	covered.CoverCheck = true
	coverBody := renderStitchReview(t, StitchReviewBoard(StitchReviewView{Item: &covered}))
	if !strings.Contains(coverBody, covered.ThumbnailURL) || !strings.Contains(coverBody, "Selected thumbnail") || !strings.Contains(coverBody, "The cut is already approved. This cover changed.") {
		t.Fatal("cover check is missing the thumbnail or the sentence")
	}
	if strings.Contains(coverBody, "No rendered thumbnail selected.") {
		t.Fatal("a selected cover still says none is selected")
	}
	if strings.Contains(one, "data-stitch-live-stage") || strings.Contains(one, "data-live-preview") {
		t.Fatal("empty project still mounts a preview")
	}
	liveItem := bare
	liveItem.ID = "44444444-4444-4444-4444-444444444444"
	liveItem.Revision = 4
	liveItem.CanLivePreview = true
	board := renderStitchReview(t, StitchReviewBoard(StitchReviewView{Item: &liveItem}))
	if !strings.Contains(board, "/review/"+liveItem.ID+"/preview?rev=4") ||
		!strings.Contains(board, "Loading editor preview") || strings.Contains(board, "data-live-preview") {
		t.Fatal("review board must render independently of the live player")
	}
	live := renderStitchReview(t, StitchReviewLivePlayer(liveItem.ID, StitchReviewLive{
		Revision: 4,
		Width:    1080,
		Height:   1920,
		Timeline: stitch.Timeline{DurationUS: 2_000_000, FPS: 30, Width: 1080, Height: 1920},
	}))
	for _, want := range []string{
		"data-stitch-live-stage",
		"data-live-preview",
		"Editor preview",
		`data-transport="play"`,
		`data-transport-rate`,
		`class="stitch-review-timeline-track"`,
		`data-transport-playhead`,
		`data-transport-scrub`,
		`class="progress-fill"`,
		`aria-label="Seek video"`,
		`aria-label="Playback speed"`,
		`value="2"`,
		`>3x</option>`,
	} {
		if !strings.Contains(live, want) {
			t.Fatalf("live preview missing %s\n%s", want, live)
		}
	}
	if strings.Contains(live, "No preview for this project.") || strings.Contains(live, "<video id=\"stitch-review-player-") {
		t.Fatal("live preview fell back to an export player")
	}
	page := renderStitchReview(t, StitchReviewPage("e2e", StitchReviewView{Item: &liveItem}))
	if !strings.Contains(page, "video-player.css") {
		t.Fatal("review page does not load the custom player stylesheet")
	}
	if strings.Contains(page, "max-w-wide") || !strings.Contains(page, "px-4 py-4 h-full") {
		t.Fatal("review page should use the full container")
	}
	brokenBody := renderStitchReview(t, StitchReviewLivePlayer(liveItem.ID, StitchReviewLive{Revision: 4, Error: "source video missing"}))
	if !strings.Contains(brokenBody, "Live preview unavailable: source video missing") {
		t.Fatal("preview error was dropped")
	}
	if !strings.Contains(one, "1 approved") {
		t.Fatal("single approved count")
	}
	if !strings.Contains(one, "1 of 1") || strings.Contains(one, "/review/queue?n=") {
		t.Fatal("ends of the queue should not link further")
	}
}

func TestStitchReviewShowFilterAndIssues(t *testing.T) {
	item := StitchReviewItem{
		ID:    "55555555-5555-5555-5555-555555555555",
		Title: "Current bit",
		Index: 1,
		Total: 3,
		Show:  "Late night",
	}
	view := StitchReviewView{
		Item:  &item,
		Show:  "Late night",
		Shows: []string{"Late night", "The Experts"},
		Queue: []StitchReviewJump{
			{Index: 0, Title: "Cold open", Show: "Late night", Href: "/review/queue?n=4&show=Late%20night"},
			{Index: 1, Title: "Current bit", Show: "Late night", Portrait: true, Current: true, Href: "/review/queue?n=1&show=Late%20night"},
		},
		Issues: []StitchReviewIssue{
			{Key: "audio", Label: "Audio", Note: "Levels are hot"},
			{Key: "captions", Label: "Captions", Note: "Captions drift"},
		},
	}
	body := renderStitchReview(t, StitchReviewBoard(view))
	for _, want := range []string{
		`class="stitch-review-tools"`,
		`method="get" action="/review/queue"`,
		`for="stitch-review-show"`,
		`id="stitch-review-show"`,
		`aria-label="Filter by show"`,
		`onchange="this.form.requestSubmit()"`,
		`<option value="">All shows</option>`,
		`<option value="Late night" selected>Late night</option>`,
		`<option value="The Experts">The Experts</option>`,
		`>Show</button>`,
		`aria-label="Waiting projects"`,
		`class="stitch-review-jump" id="stitch-review-jump"`,
		`href="/review/queue?n=4&amp;show=Late%20night"`,
		`href="/review/queue?n=1&amp;show=Late%20night" class="is-current" aria-current="page"`,
		`Cold open`,
		`<span>Late night</span>`,
		`<span>Short</span>`,
		`class="stitch-review-issues"`,
		`>Common issues</legend>`,
		`name="issue" value="audio" class="stitch-review-issue" title="Levels are hot"`,
		`name="issue" value="captions" class="stitch-review-issue" title="Captions drift"`,
		`class="stitch-review-shortcuts"`,
		`Space or K plays and pauses. J/L skips 10s.`,
		`N next, P previous, A approve, D drop, 1–9, 0 and - toggle issues, F filter, S list. Select issues or add a note before sending back. Drop archives the project.`,
		`<input type="hidden" name="show" value="Late night">`,
		`/review/queue?n=0&amp;show=Late+night`,
		`/review/queue?n=2&amp;show=Late+night`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("review tools missing %s\n%s", want, body)
		}
	}
	if strings.Count(body, `aria-current="page"`) != 1 {
		t.Fatalf("expected one current jump, body:\n%s", body)
	}
	if strings.Contains(body, "Nothing in this show is waiting.") {
		t.Fatal("queue with projects rendered the empty jump list")
	}
	start := strings.Index(body, "<textarea ")
	if start < 0 {
		t.Fatal("note textarea missing")
	}
	tag := body[start : start+strings.Index(body[start:], ">")]
	if strings.Contains(tag, "required") {
		t.Fatalf("note textarea is still required: %s", tag)
	}
	if !strings.Contains(tag, `name="note"`) || !strings.Contains(tag, `maxlength="4000"`) {
		t.Fatalf("note textarea lost name or maxlength: %s", tag)
	}
	cold := strings.Index(body, `href="/review/queue?n=4&amp;show=Late%20night"`)
	coldTag := body[strings.LastIndex(body[:cold], "<a "):cold]
	if strings.Contains(coldTag, "is-current") || strings.Contains(coldTag, "aria-current") {
		t.Fatalf("other jump marked current: %s", coldTag)
	}
	missed := renderStitchReview(t, StitchReviewBoard(StitchReviewView{Show: "Missing", Shows: []string{"Kino Casino"}}))
	if !strings.Contains(missed, "Nothing in this show is waiting.") || !strings.Contains(missed, `id="stitch-review-show"`) || !strings.Contains(missed, `<option value="">All shows</option>`) || !strings.Contains(missed, `<option value="Missing" selected>Missing</option>`) {
		t.Fatal("an empty show filter hid the control")
	}
	if strings.Contains(missed, `<option value="" selected>`) {
		t.Fatal("all shows looked selected while a filter was active")
	}
	if strings.Contains(missed, "Nothing is waiting for review.") {
		t.Fatal("filtered queue used the unfiltered empty message")
	}
}

func renderStitchReview(t *testing.T, component interface {
	Render(context.Context, io.Writer) error
}) string {
	t.Helper()
	var out bytes.Buffer
	if err := component.Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// TestMobileReviewFixture renders the real page and the asynchronous player
// separately so browser tests can measure their layout across a slow load.
func TestMobileReviewFixture(t *testing.T) {
	dir := os.Getenv("REVIEW_FIXTURE_DIR")
	if dir == "" {
		t.Skip("browser fixture")
	}
	item := StitchReviewItem{ID: "44444444-4444-4444-4444-444444444444", Title: "Selected project", Revision: 4, Total: 12, CanLivePreview: true, ThumbnailURL: "/fixture-cover.jpg", Description: strings.Repeat("Review this section. ", 140)}
	view := StitchReviewView{Item: &item}
	for i := 0; i < item.Total; i++ {
		view.Queue = append(view.Queue, StitchReviewJump{Index: i, Title: "Queued project", Href: "/review/queue", Current: i == 0})
	}
	save := func(name, html string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(html), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gallery := StitchReviewGalleryView{Title: "Review", Action: "/review", SearchLabel: "Search", Loaded: 24, Shown: 24}
	for _, kind := range []string{"videos", "shorts"} {
		shelf := StitchReviewGalleryShelf{Title: kind, Kind: kind}
		for i := 0; i < 12; i++ {
			shelf.Cards = append(shelf.Cards, StitchReviewGalleryCard{Title: "Queued clip", ThumbnailURL: "/fixture-cover.jpg", Href: "/review/queue", Duration: "0:30"})
		}
		gallery.Shelves = append(gallery.Shelves, shelf)
	}
	save("gallery", renderStitchReview(t, StitchReviewGalleryPage("review", gallery)))
	gallery.ApprovedPlayer = true
	save("approved", renderStitchReview(t, StitchReviewGalleryPage("approved", gallery)))
	for _, shape := range []string{"portrait", "landscape"} {
		item.Portrait = shape == "portrait"
		w, h := 1920, 1080
		if item.Portrait {
			w, h = h, w
		}
		item.VideoURL = ""
		save(shape, renderStitchReview(t, StitchReviewPage("review", view)))
		save(shape+"-loaded", renderStitchReview(t, StitchReviewLivePlayer(item.ID, StitchReviewLive{Revision: 4, Width: w, Height: h, Timeline: stitch.Timeline{Width: w, Height: h, FPS: 30, DurationUS: 120_000_000, TimingPending: true}})))
		item.VideoURL = "/fixture.mp4"
		save(shape+"-file", renderStitchReview(t, StitchReviewPage("review", view)))
	}
}
