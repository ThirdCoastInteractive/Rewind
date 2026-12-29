package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// HandleStitchReview renders one project waiting for review.
func HandleStitchReview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(http.StatusForbidden, "Workspace required")
		}
		view, err := loadStitchReview(c.Request().Context(), dbc, reviewQueueIndex(c), reviewQueueShow(c), reviewQueueProjectID(c))
		if err != nil {
			return c.String(http.StatusInternalServerError, "Could not load the review queue.")
		}
		return templates.StitchReviewPage(username, view).Render(c.Request().Context(), c.Response())
	}
}

// HandleStitchReadyForUpload marks a reviewed project ready to upload.
func HandleStitchReadyForUpload(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handleStitchReviewAction(sm, dbc, stitch.ActionMarkUpload)
}

// HandleStitchReviewReturn sends a project that is waiting for review back to working.
func HandleStitchReviewReturn(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handleStitchReviewAction(sm, dbc, stitch.ActionClearReview)
}

// HandleStitchReviewDrop archives a project that is waiting for review and leaves it there.
func HandleStitchReviewDrop(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(http.StatusForbidden, "Workspace required")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		_, applyErr := stitch.ReviewGalleryAction(ctx, dbc.Queries(ctx), id, userID, c.FormValue("review_version"), stitch.ActionDrop, "")
		return finishStitchReview(c, dbc, reviewQueueIndex(c), applyErr)
	}
}

// HandleStitchReviewNote saves a note and sends the project back to working.
func HandleStitchReviewNote(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(http.StatusForbidden, "Workspace required")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if err := c.Request().ParseForm(); err != nil {
			return c.String(http.StatusBadRequest, "Could not read the note.")
		}
		ctx := c.Request().Context()
		note, noteErr := stitch.ComposeReviewNote(c.Request().Form["issue"], c.Request().FormValue("note"))
		var applyErr error
		if noteErr != nil {
			applyErr = noteErr
		} else {
			_, applyErr = stitch.ReviewGalleryAction(ctx, dbc.Queries(ctx), id, userID, c.FormValue("review_version"), stitch.ActionClearReview, note)
		}
		return finishStitchReview(c, dbc, reviewQueueIndex(c), applyErr)
	}
}

// HandleStitchReviewMarks saves a marker or section while the project is in review.
func HandleStitchReviewMarks(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(http.StatusForbidden, "Workspace required")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		row, err := dbc.Queries(ctx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: userID, ID: id})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return finishStitchReview(c, dbc, reviewQueueIndex(c), stitch.ErrNotFound)
			}
			return c.String(http.StatusInternalServerError, "Could not load the review queue.")
		}
		if row == nil || row.ReviewStatus != stitch.ReviewReady {
			return finishStitchReview(c, dbc, reviewQueueIndex(c), stitch.ErrReviewNotReady)
		}
		marks := stitch.ReviewMarks(row.ReviewMarks)
		var markErr error
		if c.FormValue("op") == "remove" {
			index, convErr := strconv.Atoi(strings.TrimSpace(c.FormValue("index")))
			if convErr != nil {
				markErr = stitch.ErrReviewMark
			} else {
				marks, markErr = stitch.RemoveReviewMark(marks, index)
			}
		} else {
			startUS, convErr := strconv.ParseInt(strings.TrimSpace(c.FormValue("start_us")), 10, 64)
			if convErr != nil {
				markErr = stitch.ErrReviewMark
			}
			endUS, endErr := strconv.ParseInt(strings.TrimSpace(c.FormValue("end_us")), 10, 64)
			if markErr == nil && endErr != nil {
				markErr = stitch.ErrReviewMark
			}
			if markErr == nil {
				marks, markErr = stitch.AddReviewMark(marks, stitch.ReviewMark{
					Kind: c.FormValue("kind"), StartUS: startUS, EndUS: endUS, Label: c.FormValue("label"),
				})
			}
		}
		if markErr == nil {
			raw, marshalErr := stitch.MarshalReviewMarks(marks)
			if marshalErr != nil {
				markErr = marshalErr
			} else {
				n, execErr := dbc.Queries(ctx).SetStitchReviewMarks(ctx, &db.SetStitchReviewMarksParams{ReviewMarks: raw, ID: id})
				if execErr != nil {
					markErr = execErr
				} else if n == 0 {
					markErr = stitch.ErrReviewConflict
				}
			}
		}
		return finishStitchReview(c, dbc, reviewQueueIndex(c), markErr)
	}
}

func handleStitchReviewAction(sm *auth.SessionManager, dbc *db.DatabaseConnection, action stitch.ReviewAction) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(http.StatusForbidden, "Workspace required")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		var result stitch.ReviewResult
		var applyErr error
		if action == stitch.ActionMarkUpload {
			result, applyErr = stitch.ReviewGalleryAction(ctx, dbc.Queries(ctx), id, userID, c.FormValue("review_version"), action, "")
		} else {
			result, applyErr = stitch.ApplyReview(ctx, dbc.Queries(ctx), id, userID, action)
		}
		if applyErr == nil && result.Status == stitch.ReviewUpload {
			_, exportErr := stitch_api.ReadProject(c, dbc, userID, id)
			if exportErr == nil {
				// A reviewer can approve a readable project without edit access.
				exportErr = stitch.EnsureApprovedExport(ctx, dbc, pgtype.UUID{}, id)
			}
			if exportErr != nil {
				slog.Error("approved export", "project_id", stitchReviewUUID(id), "error", exportErr)
			}
		}
		return finishStitchReview(c, dbc, reviewQueueIndex(c), applyErr)
	}
}

func finishStitchReview(c echo.Context, dbc *db.DatabaseConnection, index int, applyErr error) error {
	message := stitch.ReviewUserMessage(applyErr)
	isDatastar := strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true")
	if isDatastar && applyErr != nil && c.Path() == "/api/stitch/projects/:id/review-note" {
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.StitchReviewNoteStatus(message))
	}
	view, loadErr := loadStitchReview(c.Request().Context(), dbc, index, reviewQueueShow(c), reviewQueueProjectID(c))
	if loadErr != nil {
		return c.String(http.StatusInternalServerError, "Could not load the review queue.")
	}
	if isDatastar {
		return patchStitchReview(c, view, message)
	}
	if applyErr != nil {
		return c.String(stitchReviewHTTPStatus(applyErr), message)
	}
	return c.Redirect(http.StatusSeeOther, reviewQueueLocation(view))
}

func loadStitchReview(ctx context.Context, dbc *db.DatabaseConnection, index int, show, projectID string) (templates.StitchReviewView, error) {
	show = strings.TrimSpace(show)
	view := templates.StitchReviewView{Show: show, Issues: stitchReviewIssues()}
	tx, err := dbc.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return templates.StitchReviewView{}, err
	}
	defer tx.Rollback(ctx)
	queries := db.New(tx)
	waiting, err := queries.ListStitchReviewWaiting(ctx)
	if err != nil {
		return templates.StitchReviewView{}, err
	}
	view.Shows = reviewShowNames(waiting)
	filtered := waiting
	if show != "" {
		filtered = filterReviewByShow(waiting, show)
	}
	view.Queue = reviewQueueJumps(filtered, show)
	approved, err := queries.CountStitchReviewApproved(ctx)
	if err != nil {
		return templates.StitchReviewView{}, err
	}
	view.UploadCount = int(approved)
	if len(filtered) == 0 {
		return view, nil
	}
	if found := reviewIndexForID(filtered, projectID); found >= 0 {
		index = found
	}
	index = clampReviewIndex(index, len(filtered))
	entry := filtered[index]
	row, err := queries.GetStitchReviewItem(ctx, entry.ID)
	if err != nil {
		return templates.StitchReviewView{}, err
	}
	item := stitchReviewItem(row, entry, index, len(filtered))
	item.ReviewVersion, err = stitch.ReviewVersion(ctx, queries, entry.ID, row.Revision)
	if err != nil {
		return templates.StitchReviewView{}, err
	}
	view.Item = &item
	for i := range view.Queue {
		view.Queue[i].Current = view.Queue[i].Index == index
	}
	return view, nil
}

// HandleStitchReviewPreview loads playback after the review board has rendered.
func HandleStitchReviewPreview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(http.StatusForbidden, "Workspace required")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		revision, err := strconv.ParseInt(c.QueryParam("rev"), 10, 64)
		if err != nil || revision < 0 {
			return c.String(http.StatusBadRequest, "Invalid project revision.")
		}
		projectID := stitchReviewUUID(id)
		live := stitchReviewLive(c.Request().Context(), dbc, id, revision)
		if c.QueryParam("timings") == "1" {
			if live.Error != "" {
				return c.String(http.StatusConflict, live.Error)
			}
			c.Response().Header().Set("Cache-Control", "no-store")
			return c.JSON(http.StatusOK, map[string]any{"pending": live.Timeline.TimingPending, "intervals": live.Timeline.CensorIntervals, "captions": live.Timeline.PreviewCaptions, "note": live.Timeline.WordTimingNote})
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
			templates.StitchReviewLivePlayer(projectID, live),
			datastar.WithSelectorID(templates.StitchReviewLiveID(projectID, revision)), datastar.WithModeReplace())
	}
}

func stitchReviewLive(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID, revision int64) templates.StitchReviewLive {
	live := templates.StitchReviewLive{Revision: revision}
	row, err := dbc.Queries(ctx).GetStitchReviewPreview(ctx, &db.GetStitchReviewPreviewParams{ID: id, Revision: revision})
	if err != nil || row == nil {
		live.Error = "Preview unavailable."
		return live
	}
	if !row.EditorEnabled || len(row.Document) == 0 || string(row.Document) == "null" {
		live.Error = "This project has no editor timeline."
		return live
	}
	var document stitch.Document
	if err := json.Unmarshal(row.Document, &document); err != nil || (document.Version == 0 && len(document.Segments) == 0) {
		live.Error = "This project has no editor timeline."
		return live
	}
	live.Width, live.Height = document.Width, document.Height
	timeline, err := stitch_api.LiveTimeline(ctx, dbc, row.CreatedBy, id, document)
	if err != nil {
		live.Error = err.Error()
		return live
	}
	live.Timeline = timeline
	return live
}

func stitchReviewItem(row *db.GetStitchReviewItemRow, entry *db.ListStitchReviewWaitingRow, index, total int) templates.StitchReviewItem {
	id := stitchReviewUUID(row.ID)
	description := strings.TrimSpace(row.Description)
	item := templates.StitchReviewItem{
		ID: id, Title: row.Title, Owner: row.CreatedByName, Description: description,
		Tags: row.Tags, Playlist: strings.TrimSpace(row.YoutubePlaylist), Note: strings.TrimSpace(row.ReviewNote),
		Response: row.ReviewResponse, ResponseRevision: row.ReviewResponseRevision,
		Href: "/stitch/" + id, Portrait: entry.Portrait, Show: reviewDisplayShow(entry.ShowName), Index: index, Total: total,
		ThumbnailURL: row.ThumbnailURL, CoverCheck: row.CoverCheck,
		DescriptionEmpty: description == "", Revision: row.Revision, CanLivePreview: row.EditorEnabled,
	}
	for i, mark := range stitch.ReviewMarks(row.ReviewMarks) {
		moment := templates.StitchReviewMoment{
			Kind: "Marker", Clock: stitch.ReviewClock(mark.StartUS), Label: mark.Label, StartUS: mark.StartUS, Index: i,
		}
		if mark.Kind == stitch.ReviewSection {
			moment.Kind = "Section"
			moment.Clock = stitch.ReviewSpanClock(mark.StartUS, mark.EndUS)
		}
		item.Moments = append(item.Moments, moment)
	}
	if item.DescriptionEmpty {
		item.Description = "No description yet."
	}
	if item.Tags == nil {
		item.Tags = []string{}
	}
	for _, chapter := range stitch.ReviewChapters(row.YoutubeChapters) {
		item.Chapters = append(item.Chapters, templates.StitchReviewChapter{
			Clock: reviewChapterClock(chapter.StartSeconds), Title: chapter.Title, StartUS: int64(chapter.StartSeconds * 1e6),
		})
	}
	if row.ReviewMarkedAt.Valid {
		item.When = "Marked " + row.ReviewMarkedAt.Time.UTC().Format("Jan 2, 15:04") + " UTC"
	}
	if row.ExportID.Valid {
		exportID := stitchReviewUUID(row.ExportID)
		item.VideoURL = "/api/stitch/" + exportID + "/stream"
		item.PosterURL = "/api/stitch/" + exportID + "/poster"
	}
	return item
}

func reviewChapterClock(seconds float64) string {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
		return "0:00"
	}
	total := int(math.Floor(seconds))
	hours := total / 3600
	minutes := (total % 3600) / 60
	secs := total % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, secs)
	}
	return fmt.Sprintf("%d:%02d", minutes, secs)
}

func clampReviewIndex(n, count int) int {
	if count <= 0 || n < 0 {
		return 0
	}
	if n >= count {
		return count - 1
	}
	return n
}

const (
	reviewGalleryPath  = "/review"
	reviewQueuePath    = "/review/queue"
	reviewApprovedPath = "/review/approved"
)

// HandleStitchReviewLegacy sends the old review URL to the gallery or the queue.
func HandleStitchReviewLegacy(c echo.Context) error {
	if strings.TrimSpace(c.QueryParam("n")) != "" || strings.TrimSpace(c.QueryParam("show")) != "" || strings.TrimSpace(c.QueryParam("id")) != "" {
		target := reviewQueuePath
		if q := c.QueryString(); q != "" {
			target += "?" + q
		}
		return c.Redirect(http.StatusFound, target)
	}
	return c.Redirect(http.StatusFound, reviewGalleryPath)
}

// HandleStitchReviewApprovedLegacy sends the old approved gallery URL to /review/approved.
func HandleStitchReviewApprovedLegacy(c echo.Context) error {
	target := reviewApprovedPath
	if q := c.QueryString(); q != "" {
		target += "?" + q
	}
	return c.Redirect(http.StatusFound, target)
}

func reviewQueueIndex(c echo.Context) int {
	raw := strings.TrimSpace(c.FormValue("n"))
	if raw == "" {
		raw = strings.TrimSpace(c.QueryParam("n"))
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func reviewQueueShow(c echo.Context) string {
	raw := strings.TrimSpace(c.FormValue("show"))
	if raw == "" {
		raw = strings.TrimSpace(c.QueryParam("show"))
	}
	return raw
}

func reviewQueueProjectID(c echo.Context) string {
	raw := strings.TrimSpace(c.FormValue("id"))
	if raw == "" {
		raw = strings.TrimSpace(c.QueryParam("id"))
	}
	if _, err := uuid.Parse(raw); err != nil {
		return ""
	}
	return raw
}

func reviewIndexForID(waiting []*db.ListStitchReviewWaitingRow, id string) int {
	if id == "" {
		return -1
	}
	for i, row := range waiting {
		if row != nil && stitchReviewUUID(row.ID) == id {
			return i
		}
	}
	return -1
}

func reviewQueueLocation(view templates.StitchReviewView) string {
	n := 0
	if view.Item != nil && view.Item.Index > 0 {
		n = view.Item.Index
	}
	show := strings.TrimSpace(view.Show)
	if show == "" {
		if n <= 0 {
			return reviewQueuePath
		}
		return reviewQueuePath + "?n=" + strconv.Itoa(n)
	}
	if n <= 0 {
		return reviewQueuePath + "?show=" + url.QueryEscape(show)
	}
	return reviewQueuePath + "?n=" + strconv.Itoa(n) + "&show=" + url.QueryEscape(show)
}

func reviewDisplayShow(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "No show"
	}
	return name
}

func reviewShowNames(waiting []*db.ListStitchReviewWaitingRow) []string {
	names := make([]string, 0, len(waiting))
	for _, row := range waiting {
		if row == nil {
			continue
		}
		name := reviewDisplayShow(row.ShowName)
		if reviewShowSeen(names, name) {
			continue
		}
		names = append(names, name)
	}
	sort.SliceStable(names, func(i, j int) bool {
		return strings.ToLower(names[i]) < strings.ToLower(names[j])
	})
	if len(names) == 0 {
		return nil
	}
	return names
}

func reviewShowSeen(names []string, name string) bool {
	for _, existing := range names {
		if strings.EqualFold(existing, name) {
			return true
		}
	}
	return false
}

func filterReviewByShow(waiting []*db.ListStitchReviewWaitingRow, show string) []*db.ListStitchReviewWaitingRow {
	filtered := make([]*db.ListStitchReviewWaitingRow, 0, len(waiting))
	for _, row := range waiting {
		if row == nil {
			continue
		}
		if strings.EqualFold(reviewDisplayShow(row.ShowName), show) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func reviewQueueJumps(waiting []*db.ListStitchReviewWaitingRow, show string) []templates.StitchReviewJump {
	if len(waiting) == 0 {
		return nil
	}
	jumps := make([]templates.StitchReviewJump, 0, len(waiting))
	for i, row := range waiting {
		if row == nil {
			continue
		}
		jumps = append(jumps, templates.StitchReviewJump{
			Index:    i,
			Title:    row.Title,
			Show:     reviewDisplayShow(row.ShowName),
			Portrait: row.Portrait,
			Href:     reviewJumpHref(i, show),
		})
	}
	return jumps
}

func reviewJumpHref(index int, show string) string {
	href := reviewQueuePath + "?n=" + strconv.Itoa(index)
	if strings.TrimSpace(show) == "" {
		return href
	}
	return href + "&show=" + url.QueryEscape(show)
}

func stitchReviewIssues() []templates.StitchReviewIssue {
	catalog := stitch.ReviewIssueCatalog()
	issues := make([]templates.StitchReviewIssue, len(catalog))
	for i, issue := range catalog {
		issues[i] = templates.StitchReviewIssue{Key: issue.Key, Label: issue.Label, Note: issue.Note}
	}
	return issues
}

func stitchReviewUUID(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}

func patchStitchReview(c echo.Context, view templates.StitchReviewView, message string) error {
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	// Approve, drop, and note advance to a different project. Morphing one live preview
	// into the next walks every caption and keeps the old media element alive,
	// which locks the tab. Replace the board instead.
	opts := []datastar.PatchElementOption{datastar.WithSelectorID("stitch-review-board")}
	if reviewActionReplacesBoard(c) {
		opts = append(opts, datastar.WithModeReplace())
	}
	if err := sse.PatchElementTempl(templates.StitchReviewBoard(view), opts...); err != nil {
		return err
	}
	return sse.PatchElementTempl(templates.StitchReviewStatus(message), datastar.WithSelectorID("stitch-review-status"))
}

func reviewActionReplacesBoard(c echo.Context) bool {
	switch c.Path() {
	case "/api/stitch/projects/:id/ready-for-upload",
		"/api/stitch/projects/:id/review-note",
		"/api/stitch/projects/:id/review-return",
		"/api/stitch/projects/:id/review-drop":
		return true
	default:
		return false
	}
}

func stitchReviewHTTPStatus(err error) int {
	switch stitch.ReviewUserMessage(err) {
	case "Project not found.":
		return http.StatusNotFound
	case "Could not update the project.":
		return http.StatusInternalServerError
	default:
		return http.StatusConflict
	}
}
