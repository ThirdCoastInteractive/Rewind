package content

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/internal/db"
)

func TestApprovedGalleryFiltersAndSorts(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	rows := []*db.ListStitchReviewApprovedRow{
		approvedRow("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "Zebra bit", "Clips", "ada", false, 90*time.Minute, now.Add(-2*time.Hour), true, "Kino Casino"),
		approvedRow("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "Alpha short", "", "beau", true, 40*time.Second, now.Add(-48*time.Hour), false, ""),
		approvedRow("cccccccc-cccc-cccc-cccc-cccccccccccc", "Middle", "", "ada", false, 16*time.Minute+35*time.Second, now.Add(-26*time.Hour), false, "Kill Tony"),
	}
	all := buildApprovedGallery(rows, 3, normalizeApprovedQuery("", "", "", ""), now, nil)
	if all.Empty || all.Miss || all.Summary != "3 videos" || len(all.Shelves) != 2 {
		t.Fatalf("gallery = empty %v miss %v summary %q shelves %d", all.Empty, all.Miss, all.Summary, len(all.Shelves))
	}
	if all.Shelves[0].Kind != "videos" || all.Shelves[0].Count != "2" || all.Shelves[0].Cards[0].Title != "Zebra bit" {
		t.Fatalf("latest videos = %#v", all.Shelves[0])
	}
	if all.Shelves[0].Cards[0].Duration != "1:30:00" || all.Shelves[0].Cards[0].Show != "Kino Casino" || !strings.Contains(all.Shelves[0].Cards[0].Meta, "ada · 2h ago · Scheduled · Clips") {
		t.Fatalf("card meta = %#v", all.Shelves[0].Cards[0])
	}
	if all.Shelves[1].Kind != "shorts" || all.Shelves[1].Cards[0].Duration != "0:40" || all.Shelves[1].Cards[0].Show != "" || all.Shelves[1].Cards[0].Meta != "beau · 2d ago" {
		t.Fatalf("short = %#v", all.Shelves[1])
	}
	if all.Shelves[0].Cards[0].Href != "/stitch/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" || all.Shelves[0].Cards[0].ThumbnailURL == "" || all.Shelves[0].Cards[0].VideoURL != "" {
		t.Fatalf("link = %#v", all.Shelves[0].Cards[0])
	}
	if !all.ApprovedPlayer {
		t.Fatal("approved gallery hid the export player")
	}

	shorts := buildApprovedGallery(rows, 3, normalizeApprovedQuery("alpha", "", "portrait", "oldest"), now, nil)
	if shorts.Summary != "1 of 3" || len(shorts.Shelves) != 1 || shorts.Shelves[0].Kind != "shorts" {
		t.Fatalf("short search = %#v", shorts.Shelves)
	}
	byShow := buildApprovedGallery(rows, 3, normalizeApprovedQuery("", "kill tony", "videos", "title"), now, nil)
	if len(byShow.Shelves) != 1 || byShow.Shelves[0].Cards[0].Title != "Middle" {
		t.Fatalf("show filter = %#v", byShow.Shelves)
	}
	longest := buildApprovedGallery(rows, 3, normalizeApprovedQuery("", "", "all", "longest"), now, nil)
	if longest.Shelves[0].Cards[0].Title != "Zebra bit" || longest.Shelves[0].Cards[1].Title != "Middle" {
		t.Fatalf("longest = %s then %s", longest.Shelves[0].Cards[0].Title, longest.Shelves[0].Cards[1].Title)
	}
	miss := buildApprovedGallery(rows, 3, normalizeApprovedQuery("missing", "", "", ""), now, nil)
	if !miss.Miss || len(miss.Shelves) != 0 || miss.Summary != "0 of 3" {
		t.Fatalf("miss = %+v", miss)
	}
	empty := buildApprovedGallery(nil, 0, approvedQuery{}, now, nil)
	if !empty.Empty || empty.Summary != "No approved videos yet." {
		t.Fatalf("empty = %+v", empty)
	}
	capped := buildApprovedGallery(rows[:1], 40, approvedQuery{}, now, nil)
	if capped.Notice != "40 are approved. This page lists the 1 most recent." {
		t.Fatalf("notice = %q", capped.Notice)
	}
	if got := approvedGalleryHref(approvedQuery{q: "a b", show: "Kino Casino", format: "shorts", sort: "oldest"}, "shorts", "oldest"); got != "/review/approved?format=shorts&q=a+b&show=Kino+Casino&sort=oldest" {
		t.Fatalf("href = %s", got)
	}
	if got := approvedGalleryHref(approvedQuery{}, "all", "latest"); got != "/review/approved" {
		t.Fatalf("default href = %s", got)
	}
}

func TestReviewApprovedLocationKeepsFilters(t *testing.T) {
	e := echo.New()
	body := strings.NewReader("reason=bad+cover&q=casino&show=Kino+Casino&format=shorts&sort=oldest")
	req := httptest.NewRequest(http.MethodPost, "/review/approved/x/return", body)
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	c := e.NewContext(req, httptest.NewRecorder())
	if got := reviewApprovedLocation(c, ""); got != "/review/approved?format=shorts&q=casino&show=Kino+Casino&sort=oldest" {
		t.Fatalf("success = %s", got)
	}
	got := reviewApprovedLocation(c, "This project is scheduled.")
	want := "/review/approved?error=This+project+is+scheduled.&format=shorts&q=casino&show=Kino+Casino&sort=oldest"
	if got != want {
		t.Fatalf("error = %s", got)
	}
	bare := e.NewContext(httptest.NewRequest(http.MethodPost, "/review/approved/x/return", nil), httptest.NewRecorder())
	if got = reviewApprovedLocation(bare, "Choose a project."); got != "/review/approved?error=Choose+a+project." {
		t.Fatalf("bare = %s", got)
	}
}

func TestGalleryDurationAndWhen(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	if galleryDuration(0) != "" {
		t.Fatal("duration zero")
	}
	if galleryDuration((12*time.Minute + 57*time.Second).Microseconds()) != "12:57" {
		t.Fatalf("clock = %s", galleryDuration((12*time.Minute + 57*time.Second).Microseconds()))
	}
	if galleryDuration((1*time.Hour + 16*time.Minute + 35*time.Second).Microseconds()) != "1:16:35" {
		t.Fatalf("long clock = %s", galleryDuration((1*time.Hour + 16*time.Minute + 35*time.Second).Microseconds()))
	}
	if galleryWhen(time.Time{}, now) != "" || galleryWhen(now.Add(-30*time.Second), now) != "just now" {
		t.Fatal("empty or just now")
	}
	if galleryWhen(now.Add(-2*time.Hour), now) != "2h ago" || galleryWhen(now.Add(-13*24*time.Hour), now) != "13d ago" {
		t.Fatalf("when = %q %q", galleryWhen(now.Add(-2*time.Hour), now), galleryWhen(now.Add(-13*24*time.Hour), now))
	}
	if galleryWhen(now.Add(-40*24*time.Hour), now) != "Sep 30, 2026" {
		t.Fatalf("old = %s", galleryWhen(now.Add(-40*24*time.Hour), now))
	}
}

func TestReviewQueueGalleryOpensThePlayer(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	rows := []*db.ListStitchReviewWaitingRow{
		waitingGalleryRow("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "Zebra bit", "Clips", "ada", false, 90*time.Minute, now.Add(-2*time.Hour), true, "Kino Casino"),
		waitingGalleryRow("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "Alpha short", "", "beau", true, 40*time.Second, now.Add(-48*time.Hour), false, ""),
	}
	all := buildReviewQueueGallery(rows, 2, normalizeApprovedQuery("", "", "", ""), now)
	if all.Title != "Review" || all.Action != "/review" || all.Empty || all.Summary != "2 videos" || len(all.Shelves) != 2 {
		t.Fatalf("queue gallery title %q action %q empty %v summary %q shelves %d", all.Title, all.Action, all.Empty, all.Summary, len(all.Shelves))
	}
	if all.Shelves[0].Cards[0].Href != "/review/queue?id=aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" || all.Shelves[0].Cards[0].Duration != "1:30:00" || all.Shelves[0].Cards[0].VideoURL != "" || all.ApprovedPlayer {
		t.Fatalf("card = %#v player %v", all.Shelves[0].Cards[0], all.ApprovedPlayer)
	}
	if card := all.Shelves[0].Cards[0]; card.ReturnURL != "" || card.ProjectID != rows[0].ID.String() || len(card.ReviewVersion) != 64 {
		t.Fatal("waiting cards need a versioned selection and must not use the approved return route")
	}
	if len(all.Links) != 2 || all.Links[0].Href != "/review/queue" || all.Links[1].Href != "/review/approved" {
		t.Fatalf("links = %#v", all.Links)
	}
	filtered := buildReviewQueueGallery(rows, 4, normalizeApprovedQuery("", "Kino Casino", "videos", "latest"), now)
	if filtered.Summary != "1 of 2" || len(filtered.Shelves) != 1 || filtered.Shelves[0].Cards[0].Href != "/review/queue?id=aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa&show=Kino+Casino" {
		t.Fatalf("filtered = %#v", filtered.Shelves)
	}
	if filtered.Links[0].Href != "/review/queue?show=Kino+Casino" || filtered.Notice != "4 are waiting. This page lists the 2 most recent." {
		t.Fatalf("play %s notice %q", filtered.Links[0].Href, filtered.Notice)
	}
	empty := buildReviewQueueGallery(nil, 0, approvedQuery{}, now)
	if !empty.Empty || empty.EmptyText != "Nothing is waiting for review." || empty.Summary != "No videos are waiting." {
		t.Fatalf("empty = %+v", empty)
	}
}

func TestReviewSelectionBindsDisplayedCover(t *testing.T) {
	now := time.Now()
	row := waitingGalleryRow("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "Title", "", "ada", false, time.Minute, now, false, "")
	row.RenderedID = row.ID
	card := func() string {
		view := buildReviewQueueGallery([]*db.ListStitchReviewWaitingRow{row}, 1, approvedQuery{}, now)
		c := view.Shelves[0].Cards[0]
		return c.ProjectID + ":" + c.ReviewVersion
	}
	before := card()
	row.RenderedRev++
	if before == card() {
		t.Fatal("rendering another cover must invalidate the old selection even at the same edit revision")
	}
	items, err := parseReviewSelection(before)
	if err != nil || len(items) != 1 || items[0].ID != row.ID {
		t.Fatalf("invalid card selection: %v %v", items, err)
	}
	for _, raw := range []string{"", row.ID.String(), before + ",", before + ",invalid", strings.Repeat(before+",", 1000) + before} {
		if _, err := parseReviewSelection(raw); err == nil {
			t.Fatalf("accepted malformed selection (%d bytes)", len(raw))
		}
	}
}

func waitingGalleryRow(id, title, playlist, owner string, portrait bool, length time.Duration, at time.Time, scheduled bool, show string) *db.ListStitchReviewWaitingRow {
	parsed := pgtype.UUID{}
	if err := parsed.Scan(id); err != nil {
		panic(err)
	}
	return &db.ListStitchReviewWaitingRow{
		ID: parsed, Title: title, YoutubePlaylist: playlist, CreatedByName: owner,
		QueueTime: pgtype.Timestamptz{Time: at, Valid: true}, Portrait: portrait,
		DurationUs: length.Microseconds(), ThumbnailURL: "/stitch/thumbnails/" + id + ".jpg?rev=3",
		Scheduled: scheduled, ShowName: show,
	}
}

func TestApprovedGalleryExportURL(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	withExport := approvedRow("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "Ready cut", "", "ada", false, time.Minute, now, false, "Kino Casino")
	if err := withExport.ExportID.Scan("dddddddd-dddd-dddd-dddd-dddddddddddd"); err != nil {
		t.Fatal(err)
	}
	plain := approvedRow("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "Source only", "", "beau", true, 40*time.Second, now.Add(-time.Hour), false, "")
	view := buildApprovedGallery([]*db.ListStitchReviewApprovedRow{withExport, plain}, 2, approvedQuery{}, now, nil)
	if !view.ApprovedPlayer || len(view.Shelves) != 2 {
		t.Fatalf("player %v shelves %d", view.ApprovedPlayer, len(view.Shelves))
	}
	ready := view.Shelves[0].Cards[0]
	if ready.Title != "Ready cut" || ready.Href != "/stitch/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" || ready.VideoURL != "/api/stitch/dddddddd-dddd-dddd-dddd-dddddddddddd/stream" {
		t.Fatalf("export card = %#v", ready)
	}
	if ready.ProjectID != "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" || ready.ReturnURL != "/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/return" || ready.DropURL != "/review/approved/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa/drop" {
		t.Fatalf("return = %s %s %s", ready.ProjectID, ready.ReturnURL, ready.DropURL)
	}
	source := view.Shelves[1].Cards[0]
	if source.Title != "Source only" || source.VideoURL != "" || source.Href != "/stitch/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb" {
		t.Fatalf("source card = %#v", source)
	}
	if source.ProjectID != "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb" || source.ReturnURL != "/review/approved/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb/return" || source.DropURL != "/review/approved/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb/drop" {
		t.Fatalf("source return = %s %s %s", source.ProjectID, source.ReturnURL, source.DropURL)
	}
}

func approvedRow(id, title, playlist, owner string, portrait bool, length time.Duration, at time.Time, scheduled bool, show string) *db.ListStitchReviewApprovedRow {
	parsed := pgtype.UUID{}
	if err := parsed.Scan(id); err != nil {
		panic(err)
	}
	return &db.ListStitchReviewApprovedRow{
		ID: parsed, Title: title, YoutubePlaylist: playlist, CreatedByName: owner,
		ApprovedAt: pgtype.Timestamptz{Time: at, Valid: true}, Portrait: portrait,
		DurationUs: length.Microseconds(), ThumbnailURL: "/stitch/thumbnails/" + id + ".jpg?rev=3",
		Scheduled: scheduled, ShowName: show,
	}
}
