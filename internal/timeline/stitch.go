package timeline

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/wiki"
)

type cardSeg struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	VideoID    string `json:"video_id,omitempty"`
	Text       string `json:"text,omitempty"`
	StartUS    int64  `json:"start_us"`
	SourceInUS int64  `json:"source_in_us"`
	DurationUS int64  `json:"duration_us"`
}

// StitchFromTimeline builds a 1920x1080 review project. It does not export.
func (s *Service) StitchFromTimeline(ctx context.Context, momentIDs []string, topicID string, autoPick int, title string, targetMinutes float64, cards bool, kind string) (StitchResult, error) {
	if topicID != "" && len(momentIDs) == 0 {
		if autoPick <= 0 {
			autoPick = 8
		}
		rows, err := s.query(ctx, `
			SELECT m.id::text FROM story_moments m
			JOIN story_moment_topics t ON t.moment_id = m.id
			WHERE t.topic_id = $1::uuid
			ORDER BY t.weight DESC, m.occurred_at DESC
			LIMIT $2`, topicID, autoPick)
		if err != nil {
			return StitchResult{}, err
		}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return StitchResult{}, err
			}
			momentIDs = append(momentIDs, id)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return StitchResult{}, err
		}
	}
	if len(momentIDs) == 0 {
		return StitchResult{}, fmt.Errorf("no moments to stitch")
	}
	moments := make([]Moment, 0, len(momentIDs))
	for _, id := range momentIDs {
		moment, err := s.momentByID(ctx, id)
		if err != nil {
			return StitchResult{}, err
		}
		moments = append(moments, moment)
	}
	sortMoments(moments)
	segments := make([]cardSeg, 0, len(moments)*2)
	var cursor int64
	var duration float64
	for i, moment := range moments {
		if cards {
			when := moment.OccurredAt
			if t, err := time.Parse(time.RFC3339, moment.OccurredAt); err == nil {
				when = t.In(time.Local).Format("Jan 2")
			}
			label := when
			if moment.Show != "" {
				label += " — " + moment.Show
			}
			label += ": " + moment.Title
			segments = append(segments, cardSeg{
				ID: fmt.Sprintf("title-%d", i+1), Type: "title", Text: label, StartUS: cursor, DurationUS: 3_000_000,
			})
			cursor += 3_000_000
			duration += 3
		}
		dur := int64((moment.EndS - moment.StartS) * 1_000_000)
		if dur < 1 {
			dur = 1_000_000
		}
		segments = append(segments, cardSeg{
			ID: fmt.Sprintf("moment-%d", i+1), Type: "video", VideoID: moment.EpisodeID,
			StartUS: cursor, SourceInUS: int64(moment.StartS * 1_000_000), DurationUS: dur,
		})
		cursor += dur
		duration += float64(dur) / 1_000_000
	}
	width, height := 1920, 1080
	if kind == "short" {
		width, height = 1080, 1920
	}
	doc := map[string]any{
		"version": 1, "title": title, "fps": 30, "width": width, "height": height,
		"segments": segments, "captions": []any{}, "overlays": []any{},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return StitchResult{}, err
	}
	var owner string
	err = s.row(ctx, `SELECT id::text FROM users WHERE role = 'admin' AND enabled AND deleted_at IS NULL LIMIT 1`).Scan(&owner)
	if err != nil {
		err = s.row(ctx, `SELECT id::text FROM users WHERE deleted_at IS NULL LIMIT 1`).Scan(&owner)
	}
	if err != nil {
		return StitchResult{}, fmt.Errorf("no user to own the stitch")
	}
	desc := ""
	if targetMinutes >= 8 {
		desc = fmt.Sprintf("Target %.0f minutes.", targetMinutes)
	}
	var id string
	err = s.row(ctx, `
		INSERT INTO stitch_projects (created_by, title, description, document, segments, global_filters, document_version, revision, editor_enabled, undo_stack, redo_stack, review_status, created_by_agent)
		VALUES ($1::uuid,$2,$3,$4::jsonb,$5::jsonb,'[]'::jsonb,1,0,true,'{}','{}','review','timeline')
		RETURNING id::text`, owner, title, desc, raw, raw).Scan(&id)
	if err != nil {
		return StitchResult{}, err
	}
	return StitchResult{ProjectID: id, Status: "review", DurationS: duration}, nil
}

// DistillTopic writes a draft wiki page. It does not publish.
func (s *Service) DistillTopic(ctx context.Context, topicID, mode string) (DistillResult, error) {
	if mode == "" {
		mode = "draft"
	}
	topic, err := s.topicByID(ctx, topicID)
	if err != nil {
		return DistillResult{}, err
	}
	view, err := s.GetTimeline(ctx, topicID, "", time.Time{}, time.Time{}, "")
	if err != nil {
		return DistillResult{}, err
	}
	var body strings.Builder
	body.WriteString("# ")
	body.WriteString(topic.Title)
	body.WriteString("\n\n")
	if topic.Summary != "" {
		body.WriteString(topic.Summary)
		body.WriteString("\n\n")
	}
	body.WriteString("## Chronology\n\n")
	ids := make([]string, 0, len(view.Moments))
	for _, moment := range view.Moments {
		ids = append(ids, moment.ID)
		when := moment.OccurredAt
		if t, err := time.Parse(time.RFC3339, moment.OccurredAt); err == nil {
			when = t.Format("Jan 2")
		}
		fmt.Fprintf(&body, "- %s — [%s](rewind://moment/%s)", when, moment.Title, moment.ID)
		if moment.Notes != "" {
			body.WriteString(". ")
			body.WriteString(moment.Notes)
		}
		body.WriteString("\n")
	}
	store := wiki.New(s.db)
	rev := int32(0)
	if page, getErr := store.Get(ctx, wiki.TreeTopic, topic.Slug); getErr == nil {
		rev = page.Revision
	}
	page, err := store.Put(ctx, wiki.PutInput{
		Tree: wiki.TreeTopic, Slug: topic.Slug, Title: topic.Title, Body: body.String(),
		ExpectedRevision: rev, Summary: "Timeline distill", ForceStatus: wiki.StatusDraft,
		Actor: wiki.Actor{Kind: "agent", ID: "timeline"},
	})
	if err != nil {
		return DistillResult{}, err
	}
	_ = s.exec(ctx, `UPDATE story_topics SET wiki_page_id=$2 WHERE id=$1::uuid`, topicID, "topic/"+page.Slug)
	_ = s.emit(ctx, "wiki.distill", map[string]any{"topic_id": topicID, "slug": page.Slug})
	return DistillResult{
		WikiPageID: "topic/" + page.Slug, DraftURL: "/wiki/topic/" + page.Slug, CitedMomentIDs: ids,
	}, nil
}

func sortMoments(moments []Moment) {
	for i := 1; i < len(moments); i++ {
		for j := i; j > 0 && moments[j].OccurredAt < moments[j-1].OccurredAt; j-- {
			moments[j], moments[j-1] = moments[j-1], moments[j]
		}
	}
}
