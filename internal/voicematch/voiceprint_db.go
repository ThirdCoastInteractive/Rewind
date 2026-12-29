package voicematch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

// DBStore reads and writes voice profiles in Postgres.
// It does not update video_speaker_identities, and a relabel writes only the
// requested video. creator_id is left unset so a show creator is not enrolled.
type DBStore struct {
	dbc *db.DatabaseConnection
}

// NewDBStore returns a catalog backed by dbc. A nil connection fails closed.
func NewDBStore(dbc *db.DatabaseConnection) *DBStore {
	return &DBStore{dbc: dbc}
}

type rowQuery interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *DBStore) ready() error {
	if s == nil || s.dbc == nil || s.dbc.Pool == nil {
		return ErrDatabaseUnavailable
	}
	return nil
}

// Enroll creates or reuses the person's one profile when the speaker span
// meets the resemblyzer minimums. dry_run writes nothing.
func (s *DBStore) Enroll(ctx context.Context, in EnrollRequest) (EnrollResult, error) {
	if err := s.ready(); err != nil {
		return EnrollResult{}, err
	}
	personID, videoID, speaker, err := enrollmentIDs(in)
	if err != nil {
		return EnrollResult{}, err
	}
	snap, err := s.readEnroll(ctx, s.dbc, db.New(s.dbc), personID, videoID, speaker)
	if err != nil {
		return EnrollResult{}, err
	}
	status, err := DecideEnroll(snap.facts(in.DryRun))
	if err != nil {
		return EnrollResult{}, err
	}
	if in.SampleSpans != nil || in.AssembleFragments {
		return s.enrollCurated(ctx, in, snap, personID, videoID, speaker)
	}
	if status != StatusEnrolled {
		return snap.result(status, in.DryRun), nil
	}
	actor, err := parseID(in.ActorID)
	if err != nil {
		return EnrollResult{}, ErrActorRequired
	}
	tx, err := s.dbc.Begin(ctx)
	if err != nil {
		return EnrollResult{}, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	snap, err = s.readEnroll(ctx, tx, q, personID, videoID, speaker)
	if err != nil {
		return EnrollResult{}, err
	}
	status, err = DecideEnroll(snap.facts(false))
	if err != nil || status != StatusEnrolled {
		if err != nil {
			return EnrollResult{}, err
		}
		return snap.result(status, false), nil
	}
	profile, err := q.UpsertVoiceProfile(ctx, &db.UpsertVoiceProfileParams{
		TenantID:    snap.tenant,
		PersonID:    personID,
		Eligibility: "public_figure",
		ActorID:     actor,
	})
	if err != nil {
		return EnrollResult{}, err
	}
	if _, err = q.UpsertVoiceProfileReference(ctx, &db.UpsertVoiceProfileReferenceParams{
		ProfileID:         profile.ID,
		VideoID:           videoID,
		SourceFingerprint: snap.sourceFP,
		TurnHash:          snap.turnHash,
		Speaker:           speaker,
		ActorID:           actor,
	}); err != nil {
		return EnrollResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return EnrollResult{}, err
	}
	result := snap.result(StatusEnrolled, false)
	result.VoiceprintID = idString(profile.ID)
	return result, nil
}

// List returns one profile per person. personID empty lists the catalog.
// An empty slice means nothing is enrolled.
func (s *DBStore) List(ctx context.Context, personID string) ([]Voiceprint, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	query := listVoiceprintsSQL
	videoQuery := listVoiceprintVideosSQL
	var args []any
	if strings.TrimSpace(personID) != "" {
		id, err := parseID(personID)
		if err != nil {
			return nil, fmt.Errorf("invalid uuid")
		}
		query = listVoiceprintsByPersonSQL
		videoQuery = listVoiceprintVideosByPersonSQL
		args = append(args, id)
	}
	rows, err := s.dbc.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Voiceprint{}
	byID := map[string]int{}
	for rows.Next() {
		var item Voiceprint
		var samples int64
		var updated time.Time
		if err = rows.Scan(&item.ID, &item.PersonID, &item.Name, &samples, &item.SpeechSeconds, &updated); err != nil {
			return nil, err
		}
		item.Model = Model
		item.SampleCount = int(samples)
		item.Videos = []string{}
		if !updated.IsZero() {
			item.UpdatedAt = updated.UTC().Format(time.RFC3339)
		}
		byID[item.ID] = len(out)
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	videos, err := s.dbc.Query(ctx, videoQuery, args...)
	if err != nil {
		return nil, err
	}
	defer videos.Close()
	for videos.Next() {
		var profileID, videoID string
		if err = videos.Scan(&profileID, &videoID); err != nil {
			return nil, err
		}
		idx, ok := byID[profileID]
		if !ok || videoID == "" {
			continue
		}
		out[idx].Videos = append(out[idx].Videos, videoID)
	}
	if err = videos.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Videos = sortedIDs(out[i].Videos)
		out[i].Version = len(out[i].Videos)
	}
	return out, nil
}

// Relabel scores one diarization speaker on one video. Human labels are not
// overwritten. An ambiguous pair of people is returned and not stored.
func (s *DBStore) Relabel(ctx context.Context, in RelabelRequest) (RelabelResult, error) {
	if err := s.ready(); err != nil {
		return RelabelResult{}, err
	}
	personID, videoID, speaker, err := relabelIDs(in)
	if err != nil {
		return RelabelResult{}, err
	}
	snap, err := s.readRelabel(ctx, s.dbc, db.New(s.dbc), personID, videoID, speaker, false)
	if err != nil {
		return RelabelResult{}, err
	}
	result, err := DecideRelabel(snap.facts(in.DryRun))
	if err != nil || in.DryRun || result.Status != StatusRelabeled {
		return result, err
	}
	tx, err := s.dbc.Begin(ctx)
	if err != nil {
		return RelabelResult{}, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	snap, err = s.readRelabel(ctx, tx, q, personID, videoID, speaker, true)
	if err != nil {
		return RelabelResult{}, err
	}
	result, err = DecideRelabel(snap.facts(false))
	if err != nil || result.Status != StatusRelabeled {
		return result, err
	}
	profileID, err := parseID(result.ProfileID)
	if err != nil {
		return RelabelResult{}, ErrInvalidInput
	}
	if err = q.UpsertVoiceAutoMatch(ctx, &db.UpsertVoiceAutoMatchParams{
		VideoID:           videoID,
		SourceFingerprint: snap.sourceFP,
		TurnHash:          snap.turnHash,
		Speaker:           speaker,
		ProfileID:         profileID,
		ModelFingerprint:  result.ModelFingerprint,
		Score:             result.Score,
		Margin:            result.Margin,
	}); err != nil {
		return RelabelResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return RelabelResult{}, err
	}
	return result, nil
}

type enrollSnap struct {
	factsFn      EnrollFacts
	name         string
	tenant       pgtype.UUID
	sourceFP     string
	turnHash     string
	voiceprintID string
	version      int
	videos       []string
	samples      int
	seconds      float64
}

func (s enrollSnap) facts(dryRun bool) EnrollFacts {
	facts := s.factsFn
	facts.DryRun = dryRun
	return facts
}

func (s enrollSnap) result(status string, dryRun bool) EnrollResult {
	out := enrollResult(status, dryRun, s.factsFn.PersonID, s.name, s.samples, s.seconds)
	if status == StatusEnrolled || status == StatusWouldEnroll {
		out.VoiceprintID = s.voiceprintID
		out.Version = s.version
		out.Videos = append([]string(nil), s.videos...)
	}
	return out
}

func (s *DBStore) readEnroll(ctx context.Context, q rowQuery, queries *db.Queries, personID, videoID pgtype.UUID, speaker string) (enrollSnap, error) {
	name, show, found, err := lookupPerson(ctx, q, personID)
	if err != nil {
		return enrollSnap{}, err
	}
	snap := enrollSnap{factsFn: EnrollFacts{PersonID: idString(personID), ShowCreator: show, PersonFound: found}}
	snap.name = name
	if show || !found {
		return snap, nil
	}
	tenant, err := queries.GetSpeakerIdentityVideoTenant(ctx, videoID)
	if err != nil {
		if missingRow(err) {
			return snap, nil
		}
		return enrollSnap{}, err
	}
	snap.factsFn.VideoFound = true
	snap.tenant = tenant
	turns, err := queries.GetSpeakerTurns(ctx, videoID)
	if err != nil {
		if missingRow(err) {
			return snap, nil
		}
		return enrollSnap{}, err
	}
	if strings.TrimSpace(turns.SourceFingerprint) == "" || strings.TrimSpace(turns.TurnHash) == "" {
		return snap, nil
	}
	decoded, err := decodeTurns(turns.Turns)
	if err != nil {
		return enrollSnap{}, err
	}
	snap.factsFn.TurnsAvailable = true
	snap.sourceFP = turns.SourceFingerprint
	snap.turnHash = turns.TurnHash
	samples, seconds, _ := MeasureSpeaker(decoded, speaker)
	snap.samples = samples
	snap.seconds = seconds
	snap.factsFn.SampleCount = samples
	snap.factsFn.SpeechSeconds = seconds
	snap.factsFn.SpeakerFound = samples > 0
	rows, err := queries.ListVideoSpeakerIdentities(ctx, &db.ListVideoSpeakerIdentitiesParams{
		VideoID: videoID, SourceFingerprint: turns.SourceFingerprint, TurnHash: turns.TurnHash,
	})
	if err != nil {
		return enrollSnap{}, err
	}
	for _, row := range rows {
		if row == nil || strings.TrimSpace(row.Speaker) != speaker {
			continue
		}
		manual := ManualName{PersonID: idString(row.PersonID), Name: strings.TrimSpace(row.DisplayName)}
		if row.PersonName != nil && strings.TrimSpace(*row.PersonName) != "" {
			manual.Name = strings.TrimSpace(*row.PersonName)
		}
		snap.factsFn.Manual = &manual
		break
	}
	existingID, videos, err := profileVideos(ctx, q, tenant, personID)
	if err != nil {
		return enrollSnap{}, err
	}
	snap.voiceprintID = existingID
	snap.videos = videos
	if !containsID(snap.videos, idString(videoID)) {
		snap.videos = append(snap.videos, idString(videoID))
	}
	snap.videos = sortedIDs(snap.videos)
	snap.version = len(snap.videos)
	return snap, nil
}

type relabelSnap struct {
	videoFound   bool
	personFound  bool
	speakerFound bool
	manual       bool
	ready        bool
	reason       string
	tenant       pgtype.UUID
	sourceFP     string
	turnHash     string
	personID     string
	videoID      string
	speaker      string
	modelFP      string
	turns        []SpeechTurn
	scores       []personScore
}

func (s relabelSnap) facts(dryRun bool) RelabelFacts {
	return RelabelFacts{
		VideoFound:       s.videoFound,
		PersonFound:      s.personFound,
		SpeakerFound:     s.speakerFound,
		Manual:           s.manual,
		EmbeddingReady:   s.ready,
		PartialReason:    s.reason,
		PersonID:         s.personID,
		VideoID:          s.videoID,
		Speaker:          s.speaker,
		ModelFingerprint: s.modelFP,
		DryRun:           dryRun,
		Turns:            s.turns,
		Scores:           s.scores,
	}
}

func (s *DBStore) readRelabel(ctx context.Context, q rowQuery, queries *db.Queries, personID, videoID pgtype.UUID, speaker string, lock bool) (relabelSnap, error) {
	var err error
	found := !personID.Valid
	if personID.Valid {
		_, _, found, err = lookupPerson(ctx, q, personID)
		if err != nil {
			return relabelSnap{}, err
		}
	}
	snap := relabelSnap{
		personFound: found,
		personID:    idString(personID),
		videoID:     idString(videoID),
		speaker:     speaker,
	}
	if !found {
		return snap, nil
	}
	tenant, err := queries.GetSpeakerIdentityVideoTenant(ctx, videoID)
	if err != nil {
		if missingRow(err) {
			return snap, nil
		}
		return relabelSnap{}, err
	}
	snap.videoFound = true
	snap.tenant = tenant
	var turns *db.GetSpeakerTurnsRow
	if lock {
		locked, lockErr := queries.LockSpeakerIdentityTurns(ctx, videoID)
		if lockErr != nil {
			if missingRow(lockErr) {
				return relabelSnap{}, ErrTurnsMissing
			}
			return relabelSnap{}, lockErr
		}
		turns = &db.GetSpeakerTurnsRow{
			SourceFingerprint: locked.SourceFingerprint,
			TurnHash:          locked.TurnHash,
			Turns:             locked.Turns,
		}
	} else {
		turns, err = queries.GetSpeakerTurns(ctx, videoID)
		if err != nil {
			if missingRow(err) {
				return relabelSnap{}, ErrTurnsMissing
			}
			return relabelSnap{}, err
		}
	}
	if strings.TrimSpace(turns.SourceFingerprint) == "" || strings.TrimSpace(turns.TurnHash) == "" {
		return relabelSnap{}, ErrTurnsMissing
	}
	decoded, err := decodeTurns(turns.Turns)
	if err != nil {
		return relabelSnap{}, err
	}
	_, _, spans := MeasureSpeaker(decoded, speaker)
	snap.speakerFound = len(spans) > 0
	snap.turns = spans
	snap.sourceFP = turns.SourceFingerprint
	snap.turnHash = turns.TurnHash
	rows, err := queries.ListVideoSpeakerIdentities(ctx, &db.ListVideoSpeakerIdentitiesParams{
		VideoID: videoID, SourceFingerprint: turns.SourceFingerprint, TurnHash: turns.TurnHash,
	})
	if err != nil {
		return relabelSnap{}, err
	}
	for _, row := range rows {
		if row != nil && strings.TrimSpace(row.Speaker) == speaker {
			snap.manual = true
			break
		}
	}
	ready, reason, modelFP, scores, err := speakerScores(ctx, q, tenant, idString(videoID), speaker)
	if err != nil {
		return relabelSnap{}, err
	}
	snap.ready = ready
	snap.reason = reason
	snap.modelFP = modelFP
	rejections, err := queries.ListSpeakerMatchRejectionsForVersion(ctx, &db.ListSpeakerMatchRejectionsForVersionParams{
		VideoID: videoID, SourceFingerprint: turns.SourceFingerprint, TurnHash: turns.TurnHash,
	})
	if err != nil {
		return relabelSnap{}, err
	}
	rejected := map[string]bool{}
	for _, rejection := range rejections {
		if rejection != nil && rejection.Speaker == speaker && rejection.PersonID.Valid {
			rejected[strings.ToLower(rejection.PersonID.String())] = true
		}
	}
	if len(rejected) > 0 {
		for i := range scores {
			if rejected[strings.ToLower(scores[i].personID)] {
				scores[i].rejected = true
			}
		}
	}
	snap.scores = scores
	return snap, nil
}

func lookupPerson(ctx context.Context, q rowQuery, id pgtype.UUID) (name string, show bool, found bool, err error) {
	err = func() error {
		v, err := sqlcQueries(q).VoiceprintDbLookupPersonArgs(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&name, v); err != nil {
			return err
		}
		return nil
	}()
	if err == nil {
		return name, false, true, nil
	}
	if !missingRow(err) {
		return "", false, false, err
	}
	err = func() error {
		v, err := sqlcQueries(q).VoiceprintDbLookupPerson2Args(ctx, id)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&show, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return "", false, false, err
	}
	return "", show, false, nil
}

func profileVideos(ctx context.Context, q rowQuery, tenant, personID pgtype.UUID) (string, []string, error) {
	var profileID string
	err := func() error {
		v, err := sqlcQueries(q).VoiceprintDbProfileVideosArgs(ctx, tenant, personID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&profileID, v); err != nil {
			return err
		}
		return nil
	}()
	if missingRow(err) {
		return "", []string{}, nil
	}
	if err != nil {
		return "", nil, err
	}
	rows, err := sqlcQueries(q).VoiceprintDbProfileVideos2Args(ctx, profileID)
	if err != nil {
		return "", nil, err
	}
	videos := []string{}
	for _, sqlcRow := range rows {
		var videoID string
		if err = sqlcAssign(&videoID, sqlcRow); err != nil {
			return "", nil, err
		}
		if videoID != "" {
			videos = append(videos, videoID)
		}
	}
	return profileID, videos, err
}

func speakerScores(ctx context.Context, q rowQuery, tenant pgtype.UUID, videoID, speaker string) (bool, string, string, []personScore, error) {
	rows, err := sqlcQueries(q).VoiceprintDbSpeakerScoresArgs(ctx, tenant)
	if err != nil {
		return false, "", "", nil, err
	}
	type rawEmb struct {
		videoID  string
		speaker  string
		profile  pgtype.UUID
		personID string
		name     string
		model    string
		vector   []float64
		samples  int
		seconds  float64
	}
	var probes []rawEmb
	var gallery []rawEmb
	sawShort := false
	for _, sqlcRow := range rows {
		var row rawEmb
		var raw []byte
		var samples int32
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&row.videoID, sqlcRow.RVideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&row.speaker, sqlcRow.Speaker); err != nil {
				return err
			}
			if err := sqlcAssign(&row.profile, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&row.personID, sqlcRow.PPersonID); err != nil {
				return err
			}
			if err := sqlcAssign(&row.name, sqlcRow.Name); err != nil {
				return err
			}
			if err := sqlcAssign(&row.model, sqlcRow.ModelFingerprint); err != nil {
				return err
			}
			if err := sqlcAssign(&raw, sqlcRow.VectorJson); err != nil {
				return err
			}
			if err := sqlcAssign(&samples, sqlcRow.SampleCount); err != nil {
				return err
			}
			if err := sqlcAssign(&row.seconds, sqlcRow.SpeechSeconds); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return false, "", "", nil, err
		}
		row.samples = int(samples)
		row.speaker = strings.TrimSpace(row.speaker)
		if err = json.Unmarshal(raw, &row.vector); err != nil || !validVector(row.vector) {
			continue
		}
		probe := row.videoID == videoID && row.speaker == speaker
		if row.samples < minimumSamples || row.seconds < minimumSpeechSeconds {
			if probe {
				sawShort = true
			}
			continue
		}
		if probe {
			probes = append(probes, row)
			continue
		}
		if row.videoID != videoID {
			gallery = append(gallery, row)
		}
	}
	if err != nil {
		return false, "", "", nil, err
	}
	if len(probes) == 0 {
		if sawShort {
			return false, embeddingTooShort, "", nil, nil
		}
		return false, embeddingMissing, "", nil, nil
	}
	modelFP := probes[0].model
	support := make(referenceScores)
	best := map[string]personScore{}
	for _, seed := range gallery {
		if seed.model != modelFP {
			continue
		}
		top := -1.0
		for _, probe := range probes {
			if probe.model != modelFP {
				continue
			}
			score, ok := cosine(seed.vector, probe.vector)
			if ok && score > top {
				top = score
			}
		}
		support.record(seed.profile, seed.videoID, top)
		if top < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(seed.personID))
		if previous, ok := best[key]; ok && previous.score >= top {
			continue
		}
		best[key] = personScore{personID: seed.personID, name: seed.name, profileID: seed.profile, score: top}
	}
	scores := make([]personScore, 0, len(best))
	for _, score := range best {
		score.support = support.counts(score.profileID)
		scores = append(scores, score)
	}
	return true, "", modelFP, scores, nil
}

func enrollmentIDs(in EnrollRequest) (pgtype.UUID, pgtype.UUID, string, error) {
	personID, err := parseID(in.PersonID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, "", fmt.Errorf("invalid uuid")
	}
	videoID, err := parseID(in.VideoID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, "", fmt.Errorf("invalid uuid")
	}
	speaker := strings.TrimSpace(in.Speaker)
	if speaker == "" || utf8.RuneCountInString(speaker) > 100 {
		return pgtype.UUID{}, pgtype.UUID{}, "", ErrInvalidInput
	}
	return personID, videoID, speaker, nil
}

func relabelIDs(in RelabelRequest) (pgtype.UUID, pgtype.UUID, string, error) {
	var personID pgtype.UUID
	var err error
	if strings.TrimSpace(in.PersonID) != "" {
		personID, err = parseID(in.PersonID)
		if err != nil {
			return pgtype.UUID{}, pgtype.UUID{}, "", fmt.Errorf("invalid uuid")
		}
	}
	videoID, err := parseID(in.VideoID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, "", fmt.Errorf("invalid uuid")
	}
	speaker := strings.TrimSpace(in.Speaker)
	if speaker == "" || utf8.RuneCountInString(speaker) > 100 {
		return pgtype.UUID{}, pgtype.UUID{}, "", ErrInvalidInput
	}
	return personID, videoID, speaker, nil
}

func decodeTurns(raw []byte) ([]analysistimeline.Turn, error) {
	var turns []analysistimeline.Turn
	if err := json.Unmarshal(raw, &turns); err != nil {
		return nil, fmt.Errorf("decode diarized speaker turns: %w", err)
	}
	if err := analysistimeline.Validate(&analysistimeline.Timeline{Turns: turns}); err != nil {
		return nil, fmt.Errorf("validate diarized speaker turns: %w", err)
	}
	return turns, nil
}

func missingRow(err error) bool {
	return errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows)
}

const listVoiceprintsSQL = `
SELECT p.id::text, p.person_id::text, pe.name,
       COALESCE(SUM(e.sample_count), 0)::bigint,
       COALESCE(SUM(e.speech_seconds), 0)::float8,
       p.updated_at
FROM voice_profiles p
JOIN people pe ON pe.id = p.person_id
LEFT JOIN voice_profile_references r ON r.profile_id = p.id
LEFT JOIN voice_reference_embeddings e ON e.reference_id = r.id
WHERE p.person_id IS NOT NULL
GROUP BY p.id, p.person_id, pe.name, p.updated_at
ORDER BY pe.name, p.person_id::text
`

const listVoiceprintsByPersonSQL = `
SELECT p.id::text, p.person_id::text, pe.name,
       COALESCE(SUM(e.sample_count), 0)::bigint,
       COALESCE(SUM(e.speech_seconds), 0)::float8,
       p.updated_at
FROM voice_profiles p
JOIN people pe ON pe.id = p.person_id
LEFT JOIN voice_profile_references r ON r.profile_id = p.id
LEFT JOIN voice_reference_embeddings e ON e.reference_id = r.id
WHERE p.person_id = $1
GROUP BY p.id, p.person_id, pe.name, p.updated_at
ORDER BY pe.name, p.person_id::text
`

const listVoiceprintVideosSQL = `
SELECT p.id::text, r.video_id::text
FROM voice_profiles p
JOIN voice_profile_references r ON r.profile_id = p.id
WHERE p.person_id IS NOT NULL
`

const listVoiceprintVideosByPersonSQL = `
SELECT p.id::text, r.video_id::text
FROM voice_profiles p
JOIN voice_profile_references r ON r.profile_id = p.id
WHERE p.person_id = $1
`
