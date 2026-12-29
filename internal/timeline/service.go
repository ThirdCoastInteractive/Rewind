package timeline

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
)

// Service is the story timeline of people, topics, and moments.
type Service struct {
	db *db.DatabaseConnection
}

// New returns a timeline service. A nil database returns nil.
func New(dbc *db.DatabaseConnection) *Service {
	if dbc == nil {
		return nil
	}
	return &Service{db: dbc}
}

// Person is an editorial subject, not a face-index row.
type Person struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Aliases     []string `json:"aliases"`
	Description string   `json:"description,omitempty"`
	WikiPageID  string   `json:"wiki_page_id,omitempty"`
	ImageURL    string   `json:"image_url,omitempty"`
}

// PersonWrite is a person and whether this call created it.
type PersonWrite struct {
	Person  Person `json:"person"`
	Created bool   `json:"created"`
}

// Topic is a storyline.
type Topic struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Slug       string `json:"slug"`
	Summary    string `json:"summary,omitempty"`
	Status     string `json:"status"`
	WikiPageID string `json:"wiki_page_id,omitempty"`
}

// TopicWrite is a topic and whether this call created it.
type TopicWrite struct {
	Topic   Topic `json:"topic"`
	Created bool  `json:"created"`
}

// Moment is one tagged range on an episode.
type Moment struct {
	ID                string   `json:"id"`
	EpisodeID         string   `json:"episode_id"`
	StartS            float64  `json:"start_s"`
	EndS              float64  `json:"end_s"`
	OccurredAt        string   `json:"occurred_at"`
	Title             string   `json:"title"`
	Notes             string   `json:"notes,omitempty"`
	TranscriptExcerpt string   `json:"transcript_excerpt,omitempty"`
	SourceProjectID   string   `json:"source_project_id,omitempty"`
	Show              string   `json:"show,omitempty"`
	PersonIDs         []string `json:"person_ids"`
	TopicIDs          []string `json:"topic_ids"`
}

// MomentWrite is a moment and the id it was merged into.
type MomentWrite struct {
	Moment     Moment `json:"moment"`
	MergedInto string `json:"merged_into,omitempty"`
}

// TimelineView is one subject and its moments, oldest first.
type TimelineView struct {
	Subject any      `json:"subject"`
	Moments []Moment `json:"moments"`
	Related []Topic  `json:"related_topics"`
}

// StitchResult is a review project built from moments.
type StitchResult struct {
	ProjectID string  `json:"project_id"`
	Status    string  `json:"status"`
	DurationS float64 `json:"duration_s"`
}

// DistillResult is a draft wiki page.
type DistillResult struct {
	WikiPageID     string   `json:"wiki_page_id"`
	DraftURL       string   `json:"draft_url"`
	CitedMomentIDs []string `json:"cited_moment_ids"`
}

func (s *Service) row(ctx context.Context, q string, args ...any) pgx.Row {
	return s.db.QueryRow(ctx, q, args...)
}

func (s *Service) query(ctx context.Context, q string, args ...any) (pgx.Rows, error) {
	return s.db.Query(ctx, q, args...)
}

func (s *Service) exec(ctx context.Context, q string, args ...any) error {
	_, err := s.db.Exec(ctx, q, args...)
	return err
}

func txExec(ctx context.Context, tx pgx.Tx, q string, args ...any) error {
	_, err := tx.Exec(ctx, q, args...)
	return err
}

func txRow(ctx context.Context, tx pgx.Tx, q string, args ...any) pgx.Row {
	return tx.QueryRow(ctx, q, args...)
}

// UpsertPerson matches a name or alias, or creates the person.
func (s *Service) UpsertPerson(ctx context.Context, name string, aliases []string, description string) (PersonWrite, error) {
	aliases = clean(aliases)
	var id string
	err := s.row(ctx, `
		SELECT id::text FROM story_people
		WHERE lower(name) = lower($1)
		OR lower($1) = ANY (SELECT lower(a) FROM unnest(aliases) a)
		LIMIT 1`, name).Scan(&id)
	created := false
	if err == pgx.ErrNoRows {
		err = s.row(ctx, `
			INSERT INTO story_people (name, aliases, description) VALUES ($1,$2,$3) RETURNING id::text`,
			name, aliases, description).Scan(&id)
		created = err == nil
	} else if err == nil {
		err = s.exec(ctx, `
			UPDATE story_people SET
				aliases = (SELECT COALESCE(array_agg(DISTINCT a), '{}') FROM unnest(aliases || $2::text[]) a WHERE a <> ''),
				description = CASE WHEN $3 <> '' THEN $3 ELSE description END
			WHERE id = $1::uuid`, id, aliases, description)
	}
	if err != nil {
		return PersonWrite{}, err
	}
	person, err := s.personByID(ctx, id)
	return PersonWrite{Person: person, Created: created}, err
}

// SearchPeople resolves a name or alias.
func (s *Service) SearchPeople(ctx context.Context, query string, limit int) ([]Person, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.query(ctx, `
		SELECT id::text FROM story_people
		WHERE lower(name) LIKE '%' || lower($1) || '%'
		OR EXISTS (SELECT 1 FROM unnest(aliases) a WHERE lower(a) LIKE '%' || lower($1) || '%')
		ORDER BY name LIMIT $2`, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return s.peopleIDs(ctx, rows)
}

// UpsertTopic creates or updates a storyline by its slug.
func (s *Service) UpsertTopic(ctx context.Context, title, summary string, personIDs []string, status string) (TopicWrite, error) {
	if status == "" {
		status = "active"
	}
	slug := slugify(title)
	var id string
	err := s.row(ctx, `SELECT id::text FROM story_topics WHERE slug=$1`, slug).Scan(&id)
	created := false
	tx, errBegin := s.db.Begin(ctx)
	if errBegin != nil {
		return TopicWrite{}, errBegin
	}
	defer tx.Rollback(ctx)
	if err == pgx.ErrNoRows {
		err = txRow(ctx, tx, `
			INSERT INTO story_topics (title, slug, summary, status) VALUES ($1,$2,$3,$4) RETURNING id::text`,
			title, slug, summary, status).Scan(&id)
		created = true
	} else if err == nil {
		err = txExec(ctx, tx, `
			UPDATE story_topics SET title=$2, summary=CASE WHEN $3 <> '' THEN $3 ELSE summary END, status=$4
			WHERE id=$1::uuid`, id, title, summary, status)
	}
	if err != nil {
		return TopicWrite{}, err
	}
	for _, personID := range uuids(personIDs) {
		if err = txExec(ctx, tx, `
			INSERT INTO story_topic_people (topic_id, person_id) VALUES ($1::uuid,$2::uuid) ON CONFLICT DO NOTHING`, id, personID); err != nil {
			return TopicWrite{}, err
		}
	}
	if err = publish(ctx, tx, "topic.updated", map[string]any{"topic_id": id, "slug": slug}); err != nil {
		return TopicWrite{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return TopicWrite{}, err
	}
	topic, err := s.topicByID(ctx, id)
	return TopicWrite{Topic: topic, Created: created}, err
}

// SearchTopics lists storylines.
func (s *Service) SearchTopics(ctx context.Context, query, personID, status string, limit int) ([]Topic, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.query(ctx, `
		SELECT t.id::text FROM story_topics t
		WHERE ($1 = '' OR t.title ILIKE '%' || $1 || '%' OR t.slug = $1)
		AND ($2 = '' OR t.status = $2)
		AND ($3 = '' OR EXISTS (SELECT 1 FROM story_topic_people p WHERE p.topic_id = t.id AND p.person_id = NULLIF($3,'')::uuid))
		ORDER BY t.title LIMIT $4`, query, status, personID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Topic
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		topic, err := s.topicByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, topic)
	}
	if out == nil {
		out = []Topic{}
	}
	return out, rows.Err()
}

// TopicIDBySlug resolves a slug to an id.
func (s *Service) TopicIDBySlug(ctx context.Context, slug string) (string, error) {
	var id string
	err := s.row(ctx, `SELECT id::text FROM story_topics WHERE slug=$1`, slugify(slug)).Scan(&id)
	if err == pgx.ErrNoRows {
		err = s.row(ctx, `SELECT id::text FROM story_topics WHERE slug=$1`, slug).Scan(&id)
	}
	return id, err
}

// CreateMoment tags a range. An overlap above half on the same episode merges.
func (s *Service) CreateMoment(ctx context.Context, episodeID string, startS, endS float64, title, notes string, personIDs, topicIDs []string, sourceProjectID string) (MomentWrite, error) {
	existing, err := s.overlap(ctx, episodeID, startS, endS)
	if err != nil {
		return MomentWrite{}, err
	}
	if existing != "" {
		moment, err := s.LinkMoment(ctx, existing, personIDs, topicIDs, nil, nil)
		if err != nil {
			return MomentWrite{}, err
		}
		if notes != "" && !strings.Contains(moment.Notes, notes) {
			_ = s.exec(ctx, `UPDATE story_moments SET notes = trim(notes || ' ' || $2) WHERE id=$1::uuid`, existing, notes)
			moment, _ = s.momentByID(ctx, existing)
		}
		_ = s.emit(ctx, "moment.merged", map[string]any{"moment_id": existing, "episode_id": episodeID})
		return MomentWrite{Moment: moment, MergedInto: existing}, nil
	}
	var occurred time.Time
	if err = s.row(ctx, `SELECT COALESCE(created_at, now()) FROM videos WHERE id=$1::uuid`, episodeID).Scan(&occurred); err != nil {
		return MomentWrite{}, err
	}
	excerpt := s.excerpt(ctx, episodeID)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return MomentWrite{}, err
	}
	defer tx.Rollback(ctx)
	var id string
	err = txRow(ctx, tx, `
		INSERT INTO story_moments (episode_id, start_s, end_s, occurred_at, title, notes, transcript_excerpt, created_by, source_project_id)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,'agent', NULLIF($8,'')::uuid)
		RETURNING id::text`, episodeID, startS, endS, occurred, title, notes, excerpt, sourceProjectID).Scan(&id)
	if err != nil {
		return MomentWrite{}, err
	}
	if err = link(ctx, tx, id, personIDs, topicIDs, nil, nil); err != nil {
		return MomentWrite{}, err
	}
	if err = publish(ctx, tx, "moment.created", map[string]any{"moment_id": id, "episode_id": episodeID}); err != nil {
		return MomentWrite{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return MomentWrite{}, err
	}
	moment, err := s.momentByID(ctx, id)
	return MomentWrite{Moment: moment}, err
}

// LinkMoment adds or removes people and topics.
func (s *Service) LinkMoment(ctx context.Context, momentID string, addPerson, addTopic, removePerson, removeTopic []string) (Moment, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Moment{}, err
	}
	defer tx.Rollback(ctx)
	if err = link(ctx, tx, momentID, addPerson, addTopic, removePerson, removeTopic); err != nil {
		return Moment{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Moment{}, err
	}
	return s.momentByID(ctx, momentID)
}

// SearchMoments is a full-text search. A project id also matches source_project_id.
func (s *Service) SearchMoments(ctx context.Context, query string, personIDs, topicIDs []string, show string, from, to time.Time, limit int) ([]Moment, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.query(ctx, `
		SELECT m.id::text FROM story_moments m
		WHERE ($1 = '' OR m.id::text = $1 OR m.source_project_id::text = $1 OR m.search @@ plainto_tsquery('english', NULLIF($1,'')))
		AND (cardinality($2::uuid[]) = 0 OR (
			SELECT count(DISTINCT person_id) FROM story_moment_people mp
			WHERE mp.moment_id = m.id AND mp.person_id = ANY($2::uuid[])
		) = cardinality($2::uuid[]))
		AND (cardinality($3::uuid[]) = 0 OR (
			SELECT count(DISTINCT topic_id) FROM story_moment_topics mt
			WHERE mt.moment_id = m.id AND mt.topic_id = ANY($3::uuid[])
		) = cardinality($3::uuid[]))
		AND ($4 = '' OR EXISTS (
			SELECT 1 FROM video_shows vs JOIN creators c ON c.id = vs.show_creator_id
			WHERE vs.video_id = m.episode_id AND (c.name ILIKE '%' || $4 || '%' OR c.id::text = $4)
		))
		AND ($5::timestamptz IS NULL OR m.occurred_at >= $5)
		AND ($6::timestamptz IS NULL OR m.occurred_at < $6)
		ORDER BY m.occurred_at DESC
		LIMIT $7`, query, uuids(personIDs), uuids(topicIDs), show, nilTime(from), nilTime(to), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Moment
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		moment, err := s.momentByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, moment)
	}
	if out == nil {
		out = []Moment{}
	}
	return out, rows.Err()
}

// GetTimeline returns moments for one topic or one person.
func (s *Service) GetTimeline(ctx context.Context, topicID, personID string, from, to time.Time, show string) (TimelineView, error) {
	view := TimelineView{Moments: []Moment{}, Related: []Topic{}}
	var err error
	if topicID != "" {
		topic, err := s.topicByID(ctx, topicID)
		if err != nil {
			return view, err
		}
		view.Subject = topic
		view.Related, _ = s.related(ctx, topicID)
	} else {
		person, err := s.personByID(ctx, personID)
		if err != nil {
			return view, err
		}
		view.Subject = person
	}
	rows, err := s.query(ctx, `
		SELECT m.id::text FROM story_moments m
		WHERE ($1 = '' OR EXISTS (SELECT 1 FROM story_moment_topics mt WHERE mt.moment_id = m.id AND mt.topic_id = NULLIF($1,'')::uuid))
		AND ($2 = '' OR EXISTS (SELECT 1 FROM story_moment_people mp WHERE mp.moment_id = m.id AND mp.person_id = NULLIF($2,'')::uuid))
		AND ($3 = '' OR EXISTS (
			SELECT 1 FROM video_shows vs JOIN creators c ON c.id = vs.show_creator_id
			WHERE vs.video_id = m.episode_id AND (c.name ILIKE '%' || $3 || '%' OR c.id::text = $3)
		))
		AND ($4::timestamptz IS NULL OR m.occurred_at >= $4)
		AND ($5::timestamptz IS NULL OR m.occurred_at < $5)
		ORDER BY m.occurred_at, m.start_s`, topicID, personID, show, nilTime(from), nilTime(to))
	if err != nil {
		return view, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return view, err
		}
		moment, err := s.momentByID(ctx, id)
		if err != nil {
			return view, err
		}
		view.Moments = append(view.Moments, moment)
	}
	return view, rows.Err()
}

// LookupMoment resolves rewind://moment/{id} to the episode range.
func LookupMoment(ctx context.Context, dbc *db.DatabaseConnection, id string) (videoID, title string, start, end float64, ok bool) {
	svc := New(dbc)
	if svc == nil {
		return "", "", 0, 0, false
	}
	err := svc.row(ctx, `SELECT episode_id::text, title, start_s, end_s FROM story_moments WHERE id=$1::uuid`, id).Scan(&videoID, &title, &start, &end)
	return videoID, title, start, end, err == nil
}

func (s *Service) overlap(ctx context.Context, episodeID string, start, end float64) (string, error) {
	rows, err := s.query(ctx, `SELECT id::text, start_s, end_s FROM story_moments WHERE episode_id=$1::uuid`, episodeID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var a, b float64
		if err = rows.Scan(&id, &a, &b); err != nil {
			return "", err
		}
		if fraction(start, end, a, b) > 0.5 {
			return id, nil
		}
	}
	return "", rows.Err()
}

func fraction(a0, a1, b0, b1 float64) float64 {
	if a1 <= a0 || b1 <= b0 {
		return 0
	}
	lo, hi := a0, a1
	if b0 > lo {
		lo = b0
	}
	if b1 < hi {
		hi = b1
	}
	if hi <= lo {
		return 0
	}
	shorter := a1 - a0
	if b1-b0 < shorter {
		shorter = b1 - b0
	}
	return (hi - lo) / shorter
}

func (s *Service) personByID(ctx context.Context, id string) (Person, error) {
	var person Person
	err := s.row(ctx, `
		SELECT id::text, name, aliases, description, wiki_page_id, image_url FROM story_people WHERE id=$1::uuid`, id).Scan(
		&person.ID, &person.Name, &person.Aliases, &person.Description, &person.WikiPageID, &person.ImageURL)
	if person.Aliases == nil {
		person.Aliases = []string{}
	}
	return person, err
}

func (s *Service) topicByID(ctx context.Context, id string) (Topic, error) {
	var topic Topic
	err := s.row(ctx, `
		SELECT id::text, title, slug, summary, status, wiki_page_id FROM story_topics WHERE id=$1::uuid`, id).Scan(
		&topic.ID, &topic.Title, &topic.Slug, &topic.Summary, &topic.Status, &topic.WikiPageID)
	return topic, err
}

func (s *Service) momentByID(ctx context.Context, id string) (Moment, error) {
	var moment Moment
	var at time.Time
	err := s.row(ctx, `
		SELECT m.id::text, m.episode_id::text, m.start_s, m.end_s, m.occurred_at, m.title, m.notes, m.transcript_excerpt,
			COALESCE(m.source_project_id::text,''), COALESCE(c.name,'')
		FROM story_moments m
		LEFT JOIN video_shows vs ON vs.video_id = m.episode_id
		LEFT JOIN creators c ON c.id = vs.show_creator_id
		WHERE m.id=$1::uuid LIMIT 1`, id).Scan(
		&moment.ID, &moment.EpisodeID, &moment.StartS, &moment.EndS, &at, &moment.Title, &moment.Notes, &moment.TranscriptExcerpt, &moment.SourceProjectID, &moment.Show)
	if err != nil {
		return Moment{}, err
	}
	moment.OccurredAt = at.Format(time.RFC3339)
	moment.PersonIDs = s.ids(ctx, `SELECT person_id::text FROM story_moment_people WHERE moment_id=$1::uuid`, id)
	moment.TopicIDs = s.ids(ctx, `SELECT topic_id::text FROM story_moment_topics WHERE moment_id=$1::uuid`, id)
	return moment, nil
}

func (s *Service) ids(ctx context.Context, q, id string) []string {
	rows, err := s.query(ctx, q, id)
	if err != nil {
		return []string{}
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if rows.Scan(&v) == nil {
			out = append(out, v)
		}
	}
	return out
}

func (s *Service) peopleIDs(ctx context.Context, rows pgx.Rows) ([]Person, error) {
	var out []Person
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		person, err := s.personByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, person)
	}
	if out == nil {
		out = []Person{}
	}
	return out, rows.Err()
}

func (s *Service) related(ctx context.Context, topicID string) ([]Topic, error) {
	rows, err := s.query(ctx, `
		SELECT related_topic_id::text FROM story_topic_relations WHERE topic_id=$1::uuid`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Topic
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		topic, err := s.topicByID(ctx, id)
		if err == nil {
			out = append(out, topic)
		}
	}
	if out == nil {
		out = []Topic{}
	}
	return out, rows.Err()
}

func (s *Service) excerpt(ctx context.Context, episodeID string) string {
	var text string
	_ = s.row(ctx, `
		SELECT left(text, 280) FROM video_transcripts
		WHERE video_id=$1::uuid AND btrim(COALESCE(text,'')) <> ''
		ORDER BY CASE WHEN lang::text = 'en' THEN 0 ELSE 1 END LIMIT 1`, episodeID).Scan(&text)
	return text
}

func (s *Service) emit(ctx context.Context, kind string, data map[string]any) error {
	return webhooks.Publish(ctx, s.db.Queries(ctx), kind, pgtype.UUID{}, data)
}

func link(ctx context.Context, tx pgx.Tx, momentID string, addPerson, addTopic, removePerson, removeTopic []string) error {
	for _, id := range uuids(addPerson) {
		if err := txExec(ctx, tx, `
			INSERT INTO story_moment_people (moment_id, person_id, role) VALUES ($1::uuid,$2::uuid,'subject')
			ON CONFLICT DO NOTHING`, momentID, id); err != nil {
			return err
		}
	}
	for _, id := range uuids(addTopic) {
		if err := txExec(ctx, tx, `
			INSERT INTO story_moment_topics (moment_id, topic_id) VALUES ($1::uuid,$2::uuid)
			ON CONFLICT DO NOTHING`, momentID, id); err != nil {
			return err
		}
	}
	for _, id := range uuids(removePerson) {
		if err := txExec(ctx, tx, `DELETE FROM story_moment_people WHERE moment_id=$1::uuid AND person_id=$2::uuid`, momentID, id); err != nil {
			return err
		}
	}
	for _, id := range uuids(removeTopic) {
		if err := txExec(ctx, tx, `DELETE FROM story_moment_topics WHERE moment_id=$1::uuid AND topic_id=$2::uuid`, momentID, id); err != nil {
			return err
		}
	}
	return nil
}

func publish(ctx context.Context, tx pgx.Tx, kind string, data map[string]any) error {
	return webhooks.Publish(ctx, db.New(tx), kind, pgtype.UUID{}, data)
}

func clean(in []string) []string {
	if in == nil {
		return []string{}
	}
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[strings.ToLower(v)] {
			continue
		}
		seen[strings.ToLower(v)] = true
		out = append(out, v)
	}
	return out
}

func uuids(in []string) []string {
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if len(v) == 36 {
			out = append(out, v)
		}
	}
	if out == nil {
		return []string{}
	}
	return out
}

func nilTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func slugify(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
