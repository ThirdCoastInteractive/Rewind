package templates

import (
	"strings"
	"testing"
)

func TestReviewGallerySelectionForm(t *testing.T) {
	view := StitchReviewGalleryView{
		Title: "Review", Action: "/review", Query: "test", Sort: "title",
		Issues: []StitchReviewIssue{{Key: "bad_thumbnail", Label: "Bad thumbnail"}},
		Shelves: []StitchReviewGalleryShelf{
			{Kind: "videos", Cards: []StitchReviewGalleryCard{{ProjectID: "one", ReviewVersion: "v1", Title: "First"}}},
			{Kind: "shorts", Cards: []StitchReviewGalleryCard{{ProjectID: "two", ReviewVersion: "v2", Title: "Second"}}},
		},
	}
	body := renderStitchReview(t, StitchReviewGallery(view))
	for _, want := range []string{
		`id="review-select-mode"`, `value="one:v1"`, `value="two:v2"`, `action="/api/stitch/review/selection"`,
		`name="issue" value="bad_thumbnail"`, `<textarea id="review-selection-note"`, `name="sort" value="title"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Count(body, `id="review-feedback-form"`) != 1 || strings.Count(body, `data-selection-for="review-select-mode"`) != 2 {
		t.Fatal("both shelves should share a single feedback form")
	}
	view.ApprovedPlayer = true
	if strings.Contains(renderStitchReview(t, StitchReviewGallery(view)), "review-feedback-form") {
		t.Fatal("waiting decisions must not be available on approved cards")
	}
}

func TestStitchReviewGallery(t *testing.T) {
	view := StitchReviewGalleryView{
		Title: "Approved", Action: "/review/approved", SearchLabel: "Search approved videos",
		Links: []StitchReviewGalleryLink{{Label: "Review", Href: "/review"}},
		Query: "casino", Show: "Kino Casino", Shows: []string{"Kill Tony", "Kino Casino"},
		Format: "shorts", Sort: "oldest", Summary: "2 of 8",
		Formats: []StitchReviewGalleryChip{
			{Label: "All", Href: "/review/approved?q=casino&show=Kino+Casino&sort=oldest"},
			{Label: "Videos", Href: "/review/approved?format=videos&q=casino&show=Kino+Casino&sort=oldest"},
			{Label: "Shorts", Href: "/review/approved?q=casino&show=Kino+Casino&sort=oldest", Current: true},
		},
		Sorts: []StitchReviewGalleryChip{
			{Label: "Latest", Href: "/review/approved?format=shorts&q=casino&show=Kino+Casino"},
			{Label: "Oldest", Href: "/review/approved?format=shorts&q=casino&show=Kino+Casino&sort=oldest", Current: true},
			{Label: "Title", Href: "/review/approved?format=shorts&q=casino&show=Kino+Casino&sort=title"},
			{Label: "Longest", Href: "/review/approved?format=shorts&q=casino&show=Kino+Casino&sort=longest"},
		},
		Shelves: []StitchReviewGalleryShelf{
			{
				Title: "Videos", Kind: "videos", Count: "1",
				Cards: []StitchReviewGalleryCard{{
					Title: "Needs a person", Href: "/stitch/11111111-1111-1111-1111-111111111111",
					Show: "Kino Casino", Meta: "ada · 2h ago · Scheduled", Duration: "16:35",
					ThumbnailURL: "/stitch/thumbnails/thumb.jpg?rev=4",
				}},
			},
			{
				Title: "Shorts", Kind: "shorts", Count: "1",
				Cards: []StitchReviewGalleryCard{{
					Title: "Cold open", Href: "/stitch/22222222-2222-2222-2222-222222222222",
					Meta: "beau · 1d ago", Duration: "0:40",
				}},
			},
		},
	}
	body := renderStitchReview(t, StitchReviewGalleryPage("ada", view))
	for _, want := range []string{
		"Approved",
		"2 of 8",
		`href="/review">Review</a>`,
		`action="/review/approved"`,
		`id="approved-q"`,
		`value="casino"`,
		`name="format" value="shorts"`,
		`name="sort" value="oldest"`,
		`<option value="Kino Casino" selected>Kino Casino</option>`,
		`aria-label="Format"`,
		`aria-label="Sort"`,
		`>Latest</a>`,
		`>Oldest</a>`,
		`>Longest</a>`,
		`class="approved-chip is-current" aria-current="page"`,
		`class="approved-shelf is-videos"`,
		`class="approved-shelf is-shorts"`,
		"Needs a person",
		"Kino Casino",
		"ada · 2h ago · Scheduled",
		"16:35",
		`src="/stitch/thumbnails/thumb.jpg?rev=4"`,
		`href="/stitch/11111111-1111-1111-1111-111111111111"`,
		"Cold open",
		"beau · 1d ago",
		"0:40",
		"fa-film",
		`href="/review/approved?format=videos&amp;q=casino&amp;show=Kino+Casino&amp;sort=oldest"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("gallery missing %s", want)
		}
	}
	if strings.Contains(body, "Nothing matches") || strings.Contains(body, "Nothing is approved") {
		t.Fatal("filled gallery rendered an empty message")
	}
	if strings.Contains(body, `id="approved-player"`) {
		t.Fatal("gallery without the player flag rendered a dialog")
	}
	empty := renderStitchReview(t, StitchReviewGalleryPage("ada", StitchReviewGalleryView{Title: "Approved", Empty: true, EmptyText: "Nothing is approved yet.", Summary: "No approved videos yet."}))
	if !strings.Contains(empty, "Nothing is approved yet.") || strings.Contains(empty, `id="approved-q"`) {
		t.Fatal("empty gallery still offered filters")
	}
	miss := renderStitchReview(t, StitchReviewGalleryPage("ada", StitchReviewGalleryView{Miss: true, Summary: "0 of 3", Query: "nope"}))
	if !strings.Contains(miss, "Nothing matches these filters.") || !strings.Contains(miss, `value="nope"`) {
		t.Fatal("filter miss hid the controls")
	}
}

func TestStitchReviewGalleryExportPlayer(t *testing.T) {
	view := StitchReviewGalleryView{
		Title: "Approved", ApprovedPlayer: true, Summary: "2 videos",
		Shelves: []StitchReviewGalleryShelf{
			{
				Title: "Videos", Kind: "videos", Count: "1",
				Cards: []StitchReviewGalleryCard{{
					Title: "Ready cut", Href: "/stitch/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
					VideoURL:     "/api/stitch/dddddddd-dddd-dddd-dddd-dddddddddddd/download",
					ThumbnailURL: "/stitch/thumbnails/thumb.jpg?rev=4", Duration: "1:00",
				}},
			},
			{
				Title: "Shorts", Kind: "shorts", Count: "1",
				Cards: []StitchReviewGalleryCard{{
					Title: "No file", Href: "/stitch/cccccccc-cccc-cccc-cccc-cccccccccccc",
				}},
			},
		},
	}
	body := renderStitchReview(t, StitchReviewGalleryPage("ada", view))
	for _, want := range []string{
		`<button type="button" class="approved-card"`,
		`data-video="/api/stitch/dddddddd-dddd-dddd-dddd-dddddddddddd/download"`,
		`data-poster="/stitch/thumbnails/thumb.jpg?rev=4"`,
		`data-href="/stitch/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"`,
		`data-portrait="videos"`,
		`showModal()`,
		`id="approved-player"`,
		`onclose=`,
		`oncancel=`,
		`removeAttribute`,
		`Open in Stitch`,
		`el.closest('dialog').close()`,
		`<a class="approved-card" href="/stitch/cccccccc-cccc-cccc-cccc-cccccccccccc"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("player missing %s\n%s", want, body)
		}
	}
	if strings.Contains(body, `<a class="approved-card" href="/stitch/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"`) {
		t.Fatal("export card navigated away")
	}
	shorts := StitchReviewGalleryView{
		Title: "Approved", ApprovedPlayer: true,
		Shelves: []StitchReviewGalleryShelf{{
			Title: "Shorts", Kind: "shorts", Count: "1",
			Cards: []StitchReviewGalleryCard{{
				Title: "Cold open", Href: "/stitch/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
				VideoURL: "/api/stitch/eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee/download",
			}},
		}},
	}
	portrait := renderStitchReview(t, StitchReviewGalleryPage("ada", shorts))
	if !strings.Contains(portrait, `data-portrait="shorts"`) || !strings.Contains(portrait, `is-portrait`) {
		t.Fatal("portrait card did not mark the player")
	}
}

func TestStitchReviewGalleryReconcile(t *testing.T) {
	view := StitchReviewGalleryView{
		Title: "Approved", ApprovedPlayer: true, Summary: "1 video",
		Shelves: []StitchReviewGalleryShelf{{
			Title: "Videos", Kind: "videos", Count: "1",
			Cards: []StitchReviewGalleryCard{{
				Title: "Stuck upload", Href: "/stitch/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
				VideoURL:     "/api/stitch/dddddddd-dddd-dddd-dddd-dddddddddddd/download",
				PublishState: "needs_reconciliation", SourceLine: "Show 0:10–1:02",
				VideoIDHint: "yt-maybe", Reconcile: true,
				AttachURL:    "/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/attach-youtube",
				AuthorizeURL: "/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/authorize-upload",
			}},
		}},
	}
	body := renderStitchReview(t, StitchReviewGalleryPage("ada", view))
	for _, want := range []string{
		"needs_reconciliation",
		"Show 0:10–1:02",
		`value="yt-maybe"`,
		`action="/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/attach-youtube"`,
		`action="/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/authorize-upload"`,
		"Attach id",
		"Upload newest version",
		`name="youtube_video_id"`,
		`name="reason"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("reconcile card missing %s", want)
		}
	}
	if strings.Contains(body, "Send back") || strings.Contains(body, "/return") {
		t.Fatal("reconcile card without ReturnURL rendered send back")
	}
}

func TestStitchReviewGallerySendBack(t *testing.T) {
	with := StitchReviewGalleryView{
		Title: "Approved", ApprovedPlayer: true,
		Query: "casino", Show: "Kino Casino", Format: "shorts", Sort: "oldest",
		Shelves: []StitchReviewGalleryShelf{{
			Title: "Videos", Kind: "videos", Count: "2",
			Cards: []StitchReviewGalleryCard{
				{
					Title: "Needs another pass", Href: "/stitch/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
					ProjectID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
					ReturnURL: "/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/return",
					DropURL:   "/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/drop",
					VideoURL:  "/api/stitch/dddddddd-dddd-dddd-dddd-dddddddddddd/download",
				},
				{
					Title: "Stuck upload", Href: "/stitch/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
					ProjectID:    "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
					ReturnURL:    "/review/approved/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb/return",
					DropURL:      "/review/approved/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb/drop",
					Reconcile:    true,
					AttachURL:    "/review/approved/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb/attach-youtube",
					AuthorizeURL: "/review/approved/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb/authorize-upload",
				},
			},
		}},
	}
	body := renderStitchReview(t, StitchReviewGalleryPage("ada", with))
	for _, want := range []string{
		`action="/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/return"`,
		`action="/review/approved/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb/return"`,
		`action="/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/drop"`,
		`name="reason" value="Wrong cut"`,
		`name="reason" value="Bad thumbnail"`,
		`name="note" maxlength="4000"`,
		`placeholder="Or write a reason"`,
		`name="q" value="casino"`,
		`name="show" value="Kino Casino"`,
		`name="format" value="shorts"`,
		`name="sort" value="oldest"`,
		`fa-rotate-left`,
		`Drop</button>`,
		`class="approved-send-menu"`,
		`method="post"`,
		`id="approved-return-aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"`,
		`id="approved-drop-aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"`,
		`id="approved-return-bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"`,
		`id="approved-drop-bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"`,
		`data-on:submit__prevent="@post(el.action, {contentType:&#39;form&#39;,selector:&#39;#&#39;+el.id,filterSignals:{include:/^$/},retry:&#39;never&#39;})"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("send back missing %s\n%s", want, body)
		}
	}
	if strings.Count(body, "Send back</summary>") != 2 || strings.Count(body, "Drop</button>") != 2 || strings.Count(body, "data-on:submit__prevent") != 6 {
		t.Fatalf("send back count\n%s", body)
	}
	play := strings.Index(body, `data-video="/api/stitch/dddddddd-dddd-dddd-dddd-dddddddddddd/download"`)
	form := strings.Index(body, `action="/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/return"`)
	if play < 0 || form < play || strings.LastIndex(body[:form], "</button>") < play {
		t.Fatal("send back form is inside the play button")
	}

	without := with
	without.Shelves = []StitchReviewGalleryShelf{{
		Title: "Videos", Kind: "videos", Count: "1",
		Cards: []StitchReviewGalleryCard{{
			Title: "Fine", Href: "/stitch/cccccccc-cccc-cccc-cccc-cccccccccccc",
			VideoURL: "/api/stitch/eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee/download",
		}},
	}}
	plain := renderStitchReview(t, StitchReviewGalleryPage("ada", without))
	if strings.Contains(plain, "Send back") || strings.Contains(plain, "/return") {
		t.Fatal("card without ReturnURL rendered send back")
	}

	with.ApprovedPlayer = false
	queue := renderStitchReview(t, StitchReviewGalleryPage("ada", with))
	if strings.Contains(queue, "Send back") || strings.Contains(queue, "/return") {
		t.Fatal("gallery without the approved player rendered send back")
	}
}
