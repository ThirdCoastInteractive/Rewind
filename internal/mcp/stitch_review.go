package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func registerStitchReviewTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "return_stitch_from_review",
		Description: "Withdraw your own pending submission from human review and return the project to working. Existing reviewer feedback stays attached. Refuses other submitters, revoked editing access, and projects that are approved, archived, scheduled, or published. After editing, submit_review_batch or respond_to_revision with the saved revision. Requires mcp:write.",
	}, returnStitchFromReview(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "return_stitch_to_review",
		Description: "Send an approved stitch project you can edit back to review. upload means the project is ready to upload. The reason is stored as the review note and shown on the review page. A scheduled or published project is refused. Published is final. Do not mark a project for review by editing it. Requires mcp:write.",
	}, returnStitchToReview(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "unlock_uploaded_stitch",
		Description: "Return an uploaded stitch project to working so it can be edited and exported again. The YouTube id and calendar slot stay. Reupload the new file with publish_stitch_youtube. Omitting this call leaves the approved cut locked for agents. Idempotent when the project is already working. Refuses a project that is not uploaded, archived, or dropped. A scheduled or published slot does not move. return_stitch_to_review still refuses a published project. Requires mcp:write and project access.",
	}, unlockUploadedStitch(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_stitch_review",
		Description: "List stitch projects on the Review page. review means an agent marked it ready for a person. upload means it is marked ready to upload at its current revision. A newer revision is omitted until someone marks the project for review again. Each project includes the planned YouTube description, tags, playlist, chapters, review_note, review marks (markers and sections), export_id, show, thumbnail_url, cover_check, duplicate_of, footage_overlap, person_ids, and topic_ids. show is the longest non-bumper source. thumbnail_url is the selected rendered cover. cover_check is true when the cut is already approved and the cover changed. duplicate_of is null unless more than half of this project's source footage is already in one posted upload. footage_overlap is null, or the posted project that shares the most footage when that share is more than half or at least 90 seconds. It includes project_id, overlap_seconds, fraction, video_id, video_title, and blocks. Widely reused bumpers and end cards are left out. A shared end card is not enough. A portrait short inside a posted landscape upload is not reported. A short that repeats a posted short still is. person_ids and topic_ids are empty arrays when none are tagged. The export matches the current project revision. Archived projects and projects with a YouTube video id or a succeeded YouTube upload are omitted. Requires mcp:read.",
	}, listStitchReview(dbc))
}

type stitchReturnToReviewArgs struct {
	ProjectID string `json:"project_id" jsonschema:"Stitch project UUID."`
	Reason    string `json:"reason" jsonschema:"Required reason, 1 to 4000 characters. Stored as the review note and shown on the review page."`
}

func returnStitchFromReview(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchProjectIDArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchProjectIDArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := stitchLibraryWriter(ctx)
		if err != nil {
			return nil, nil, err
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		if err := requireDatabase(dbc); err != nil {
			return nil, nil, err
		}
		title, err := dbc.Queries(ctx).WithdrawOwnStitchReview(ctx, &db.WithdrawOwnStitchReviewParams{ID: id, ActorID: user})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, fmt.Errorf("only your own pending review submission can be withdrawn; check the project status")
		}
		if err != nil {
			return nil, nil, err
		}
		stitch.PublishReviewWithdrawn(ctx, dbc.Queries(ctx), id, user, title)
		out := reviewMarkJSON(stitch.ReviewResult{ProjectID: id, Title: title, Status: stitch.ReviewWorking, Changed: true})
		out["state"] = "working"
		out["allowed_action"] = "edit"
		return jsonResult(out)
	}
}

func unlockUploadedStitch(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchProjectIDArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchProjectIDArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := stitchLibraryWriter(ctx)
		if err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("project_id is required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		result, err := stitch.NewStore(dbc).UnlockUploaded(ctx, user, id)
		if err != nil {
			return nil, nil, err
		}
		out := reviewMarkJSON(result)
		out["uploaded"] = true
		if result.Changed {
			out["message"] = "Returned to working. The YouTube id and calendar slot stay. Edit, export, then reupload with publish_stitch_youtube."
		} else {
			out["message"] = "Already working. The YouTube id and calendar slot stay."
		}
		return jsonResult(out)
	}
}

func returnStitchToReview(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchReturnToReviewArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchReturnToReviewArgs) (*mcpsdk.CallToolResult, any, error) {
		user, err := stitchLibraryWriter(ctx)
		if err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("project_id and reason are required")
		}
		id, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		note, err := stitch.NormalizeReviewNote(a.Reason)
		if err != nil {
			return nil, nil, err
		}
		if _, err = stitch.NewStore(dbc).ResolveOwner(ctx, user, id); err != nil {
			return nil, nil, err
		}
		result, err := stitch.ReturnToReview(ctx, dbc.Queries(ctx), id, user, note)
		if err != nil {
			return nil, nil, err
		}
		out := reviewMarkJSON(result)
		out["review_note"] = note
		return jsonResult(out)
	}
}

func listStitchReview(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *struct{}) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		if err := requireStitchRead(ctx); err != nil {
			return nil, nil, err
		}
		rows, err := dbc.Queries(ctx).ListStitchReviewGallery(ctx)
		if err != nil {
			return nil, nil, err
		}
		projects := make([]map[string]any, 0, len(rows))
		reviewCount, uploadCount := 0, 0
		for _, row := range rows {
			if row == nil {
				continue
			}
			switch row.ReviewStatus {
			case stitch.ReviewReady:
				reviewCount++
			case stitch.ReviewUpload:
				uploadCount++
			}
			item := reviewListJSON(row)
			if err := attachReviewCalendarFields(ctx, dbc, uuidString(row.ID), item); err != nil {
				return nil, nil, err
			}
			projects = append(projects, item)
		}
		return jsonResult(map[string]any{
			"projects":     projects,
			"review_count": reviewCount,
			"upload_count": uploadCount,
		})
	}
}

func attachReviewCalendarFields(ctx context.Context, dbc *db.DatabaseConnection, projectID string, item map[string]any) error {
	item["duplicate_of"] = nil
	item["footage_overlap"] = nil
	item["person_ids"] = []string{}
	item["topic_ids"] = []string{}
	if !stitchDBReady(dbc) {
		return nil
	}
	cal, err := newCalendar(dbc)
	if err != nil {
		return err
	}
	hit, ok, err := cal.FootageOverlap(ctx, projectID)
	if err != nil {
		return err
	}
	if ok {
		item["footage_overlap"] = hit
		if hit.Blocks {
			item["duplicate_of"] = hit.ProjectID
		}
	}
	tl, err := newTimeline(dbc)
	if err != nil {
		return err
	}
	moments, err := tl.SearchMoments(ctx, projectID, nil, nil, "", time.Time{}, time.Time{}, 100)
	if err != nil {
		return err
	}
	people, topics := momentIDsForProject(moments, projectID)
	item["person_ids"] = people
	item["topic_ids"] = topics
	return nil
}

func momentIDsForProject(moments any, projectID string) ([]string, []string) {
	raw, err := json.Marshal(moments)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return []string{}, []string{}
	}
	var rows []map[string]any
	if json.Unmarshal(raw, &rows) != nil {
		return []string{}, []string{}
	}
	peopleSeen := map[string]struct{}{}
	topicSeen := map[string]struct{}{}
	people := make([]string, 0)
	topics := make([]string, 0)
	for _, row := range rows {
		source := firstString(row, "source_project_id", "SourceProjectID")
		if source == "" || !sameUUID(source, projectID) {
			continue
		}
		people = appendUniqueIDs(people, peopleSeen, collectIDs(row["person_ids"], "id", "person_id", "ID", "PersonID"))
		people = appendUniqueIDs(people, peopleSeen, collectIDs(row["people"], "id", "person_id", "ID", "PersonID"))
		topics = appendUniqueIDs(topics, topicSeen, collectIDs(row["topic_ids"], "id", "topic_id", "ID", "TopicID"))
		topics = appendUniqueIDs(topics, topicSeen, collectIDs(row["topics"], "id", "topic_id", "ID", "TopicID"))
	}
	return people, topics
}

func collectIDs(raw any, idKeys ...string) []string {
	if raw == nil {
		return nil
	}
	blob, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var texts []string
	if json.Unmarshal(blob, &texts) == nil {
		return texts
	}
	var objs []map[string]any
	if json.Unmarshal(blob, &objs) != nil {
		return nil
	}
	out := make([]string, 0, len(objs))
	for _, obj := range objs {
		if s := firstString(obj, idKeys...); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func appendUniqueIDs(dst []string, seen map[string]struct{}, ids []string) []string {
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		dst = append(dst, id)
	}
	if dst == nil {
		return []string{}
	}
	return dst
}

func reviewMarkJSON(result stitch.ReviewResult) map[string]any {
	return map[string]any{
		"project_id":     uuidString(result.ProjectID),
		"title":          result.Title,
		"review_status":  result.Status,
		"unchanged":      !result.Changed,
		"web_path":       "/stitch/" + uuidString(result.ProjectID),
		"review_gallery": "/review",
	}
}

func reviewListJSON(row *db.ListStitchReviewGalleryRow) map[string]any {
	marked := row.ReviewMarkedAt
	if row.ReviewStatus == stitch.ReviewUpload {
		marked = row.UploadReadyAt
	}
	tags := row.Tags
	if tags == nil {
		tags = []string{}
	}
	exportID := ""
	if row.ExportID.Valid {
		exportID = uuidString(row.ExportID)
	}
	item := map[string]any{
		"project_id":      uuidString(row.ID),
		"title":           row.Title,
		"owner":           row.CreatedByName,
		"description":     strings.TrimSpace(row.Description),
		"tags":            tags,
		"playlist":        strings.TrimSpace(row.YoutubePlaylist),
		"chapters":        stitch.ReviewChapters(row.YoutubeChapters),
		"review_note":     row.ReviewNote,
		"review_feedback": reviewFeedbackJSON(row.ReviewStatus, row.ReviewNote != "", row.ReviewNoteVersion, row.ReviewResponse, row.ReviewResponseRevision, row.Revision),
		"review_marks":    reviewMarkPayloads(row.ReviewMarks),
		"revision":        row.Revision,
		"export_id":       exportID,
		"review_status":   row.ReviewStatus,
		"portrait":        row.Portrait,
		"show":            strings.TrimSpace(row.ShowName),
		"thumbnail_url":   row.ThumbnailURL,
		"cover_check":     row.CoverCheck,
		"web_path":        "/stitch/" + uuidString(row.ID),
	}
	if marked.Valid {
		item["marked_at"] = marked.Time.UTC().Format(time.RFC3339)
	}
	return item
}

func attachStitchReview(ctx context.Context, dbc *db.DatabaseConnection, user, id pgtype.UUID, payload map[string]any) error {
	if dbc == nil || payload == nil || !id.Valid {
		return nil
	}
	row, err := dbc.Queries(ctx).GetStitchReviewState(ctx, &db.GetStitchReviewStateParams{UserID: user, ID: id})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	payload["created_by"] = row.CreatedByAgent
	payload["review_status"] = row.ReviewStatus
	payload["uploaded"] = row.Uploaded
	payload["review_note"] = row.ReviewNote
	payload["review_feedback"] = reviewFeedbackJSON(row.ReviewStatus, row.ReviewNote != "", row.ReviewNoteVersion, row.ReviewResponse, row.ReviewResponseRevision, row.Revision)
	payload["review_marks"] = reviewMarkPayloads(row.ReviewMarks)
	return nil
}

func reviewFeedbackJSON(reviewStatus string, hasNote bool, noteVersion int64, response string, responseRevision *int64, revision int64) map[string]any {
	status := "none"
	switch {
	case reviewStatus == stitch.ReviewDropped:
		status = "dropped"
	case hasNote:
		status = "awaiting_response"
		if responseRevision != nil {
			status = "response_for_earlier_revision"
			if *responseRevision == revision {
				status = "responded"
			}
		}
	}
	return map[string]any{
		"status": status, "note_version": noteVersion, "response": response,
		"response_revision": responseRevision, "project_revision": revision,
	}
}

func reviewMarkPayloads(raw []byte) []map[string]any {
	marks := stitch.ReviewMarks(raw)
	out := make([]map[string]any, 0, len(marks))
	for _, mark := range marks {
		clock := stitch.ReviewClock(mark.StartUS)
		item := map[string]any{
			"kind":     mark.Kind,
			"label":    mark.Label,
			"start_us": mark.StartUS,
			"clock":    clock,
		}
		if mark.Kind == stitch.ReviewSection {
			item["end_us"] = mark.EndUS
			item["clock"] = stitch.ReviewSpanClock(mark.StartUS, mark.EndUS)
		}
		out = append(out, item)
	}
	return out
}
