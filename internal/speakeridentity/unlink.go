package speakeridentity

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

const (
	// LinkMapping is a stored speaker → person row on one video.
	LinkMapping = "mapping"
	// LinkProposal is a derived identity proposal for that label.
	LinkProposal = "proposal"
	// LinkAuto is a voice auto-match that would otherwise keep the label assigned.
	LinkAuto = "auto"

	// EventSpeakerUnlinked is the audit event written when a mapping is removed.
	// It is not a webhook subscription type.
	EventSpeakerUnlinked = "speaker.unlinked"
)

// ErrNoTurns means this video has no saved diarization to unlink against.
var ErrNoTurns = errors.New("no speaker turns are saved for this video")

// SpeakerLink is one mapping, proposal, or auto-match on one video.
type SpeakerLink struct {
	VideoID    string
	Speaker    string
	PersonID   string
	PersonName string
	Kind       string
}

// UnlinkInput removes one speaker label's person link on one video.
type UnlinkInput struct {
	VideoID pgtype.UUID
	Speaker string
	ActorID pgtype.UUID
	DryRun  bool
}

// UnlinkResult is what unlink would change, or did change.
type UnlinkResult struct {
	VideoID            string
	Speaker            string
	PersonID           string
	Person             string
	MappingsDeleted    int
	ProposalsDeleted   int
	AutoMatchesDeleted int
	DryRun             bool
	Wrote              bool
}

// VideoSpeaker is one diarized label as get_video_speakers reports it.
type VideoSpeaker struct {
	Speaker    string `json:"speaker_label"`
	PersonID   string `json:"person_id,omitempty"`
	Person     string `json:"person,omitempty"`
	Assigned   bool   `json:"assigned"`
	Assignment string `json:"assignment"`
}

const listSpeakerMappingsSQL = `
SELECT i.speaker,
       COALESCE(i.person_id::text, ''),
       COALESCE(NULLIF(btrim(pe.name), ''), NULLIF(btrim(i.display_name), ''), '')
FROM video_speaker_identities i
LEFT JOIN people pe ON pe.id = i.person_id
WHERE i.video_id = $1`

const listSpeakerProposalsSQL = `
SELECT speaker, COALESCE(person_id::text, ''), COALESCE(person_name, '')
FROM speaker_match_proposals
WHERE video_id = $1`

const listSpeakerAutoMatchesSQL = `
SELECT m.speaker, COALESCE(p.person_id::text, ''), COALESCE(pe.name, '')
FROM voice_auto_matches m
JOIN voice_profiles p ON p.id = m.profile_id
LEFT JOIN people pe ON pe.id = p.person_id
WHERE m.video_id = $1`

const deleteSpeakerMappingSQL = `
DELETE FROM video_speaker_identities
WHERE video_id = $1 AND lower(btrim(speaker)) = lower(btrim($2))`

const deleteSpeakerProposalSQL = `
DELETE FROM speaker_match_proposals
WHERE video_id = $1 AND lower(btrim(speaker)) = lower(btrim($2))`

const deleteSpeakerAutoMatchSQL = `
DELETE FROM voice_auto_matches
WHERE video_id = $1 AND lower(btrim(speaker)) = lower(btrim($2))`

// ApplyUnlink drops this video's mapping, derived proposals, and auto-matches
// for one label. Other videos stay. dryRun reports the counts and keeps every row.
func ApplyUnlink(rows []SpeakerLink, videoID, speaker string, dryRun bool) ([]SpeakerLink, UnlinkResult) {
	videoID = strings.TrimSpace(videoID)
	speaker = strings.TrimSpace(speaker)
	kept := make([]SpeakerLink, 0, len(rows))
	result := UnlinkResult{VideoID: videoID, Speaker: speaker, DryRun: dryRun}
	best := 0
	for _, row := range rows {
		if strings.TrimSpace(row.VideoID) != videoID || !sameSpeakerLabel(row.Speaker, speaker) || !unlinkKind(row.Kind) {
			kept = append(kept, row)
			continue
		}
		switch row.Kind {
		case LinkMapping:
			result.MappingsDeleted++
			notePerson(&result, 1, row, &best)
		case LinkAuto:
			result.AutoMatchesDeleted++
			notePerson(&result, 2, row, &best)
		case LinkProposal:
			result.ProposalsDeleted++
			notePerson(&result, 3, row, &best)
		}
		if dryRun {
			kept = append(kept, row)
		}
	}
	result.Wrote = !dryRun && result.MappingsDeleted+result.ProposalsDeleted+result.AutoMatchesDeleted > 0
	return kept, result
}

// GetVideoSpeakers reports each label on one video. A label with no remaining
// mapping or auto-match is unassigned. Proposals alone do not assign a person.
func GetVideoSpeakers(rows []SpeakerLink, videoID string, labels []string) []VideoSpeaker {
	videoID = strings.TrimSpace(videoID)
	out := make([]VideoSpeaker, 0, len(labels))
	seen := map[string]struct{}{}
	for _, label := range labels {
		label = strings.TrimSpace(label)
		if label == "" {
			continue
		}
		key := strings.ToLower(label)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		var manual bool
		var manualID, manualName string
		var autoID, autoName string
		var haveAuto bool
		for _, row := range rows {
			if strings.TrimSpace(row.VideoID) != videoID || !sameSpeakerLabel(row.Speaker, label) {
				continue
			}
			switch row.Kind {
			case LinkMapping:
				manual = true
				if manualID == "" && manualName == "" {
					manualID = strings.TrimSpace(row.PersonID)
					manualName = strings.TrimSpace(row.PersonName)
				}
			case LinkAuto:
				if !haveAuto {
					autoID = strings.TrimSpace(row.PersonID)
					autoName = strings.TrimSpace(row.PersonName)
					haveAuto = true
				}
			}
		}
		sp := VideoSpeaker{Speaker: label, Assignment: "unassigned"}
		switch {
		case manual && (manualID != "" || manualName != ""):
			sp.Assigned = true
			sp.Assignment = "assigned"
			sp.PersonID = manualID
			sp.Person = manualName
		case !manual && haveAuto && (autoID != "" || autoName != ""):
			sp.Assigned = true
			sp.Assignment = "assigned"
			sp.PersonID = autoID
			sp.Person = autoName
		}
		out = append(out, sp)
	}
	return out
}

// Unlink deletes this video's speaker → person mapping, derived proposals, and
// auto-matches for one label, then writes one audit event. dryRun writes nothing.
// Other videos are not read or changed.
func Unlink(ctx context.Context, dbc *db.DatabaseConnection, in UnlinkInput) (UnlinkResult, error) {
	speaker := strings.TrimSpace(in.Speaker)
	if dbc == nil || dbc.Pool == nil || !in.VideoID.Valid || speaker == "" || utf8.RuneCountInString(speaker) > 100 {
		return UnlinkResult{}, ErrInvalidInput
	}
	if !in.DryRun && !in.ActorID.Valid {
		return UnlinkResult{}, ErrInvalidInput
	}
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return UnlinkResult{}, err
	}
	defer tx.Rollback(ctx)

	current, err := db.New(tx).LockSpeakerIdentityTurns(ctx, in.VideoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return UnlinkResult{}, ErrNoTurns
	}
	if err != nil {
		return UnlinkResult{}, err
	}
	if current.SourceFingerprint == "" || current.TurnHash == "" {
		return UnlinkResult{}, ErrNoTurns
	}
	var turns []analysistimeline.Turn
	if err = json.Unmarshal(current.Turns, &turns); err != nil {
		return UnlinkResult{}, err
	}
	if err = analysistimeline.Validate(&analysistimeline.Timeline{Turns: turns}); err != nil {
		return UnlinkResult{}, err
	}
	canonical, ok := canonicalSpeaker(turns, speaker)
	if !ok {
		return UnlinkResult{}, ErrInvalidSpeaker
	}
	rows, err := loadSpeakerLinks(ctx, tx, in.VideoID)
	if err != nil {
		return UnlinkResult{}, err
	}
	_, plan := ApplyUnlink(rows, in.VideoID.String(), canonical, in.DryRun)
	plan.Speaker = canonical
	if in.DryRun || !plan.Wrote {
		return plan, nil
	}
	nMap, err := execDelete(ctx, tx, deleteSpeakerMappingSQL, in.VideoID, canonical)
	if err != nil {
		return UnlinkResult{}, err
	}
	nProp, err := execDelete(ctx, tx, deleteSpeakerProposalSQL, in.VideoID, canonical)
	if err != nil {
		return UnlinkResult{}, err
	}
	nAuto, err := execDelete(ctx, tx, deleteSpeakerAutoMatchSQL, in.VideoID, canonical)
	if err != nil {
		return UnlinkResult{}, err
	}
	plan.MappingsDeleted = nMap
	plan.ProposalsDeleted = nProp
	plan.AutoMatchesDeleted = nAuto
	plan.Wrote = nMap+nProp+nAuto > 0
	if !plan.Wrote {
		return plan, nil
	}
	body, err := json.Marshal(map[string]any{
		"action":               "unlink_speaker_person",
		"speaker_label":        canonical,
		"person_id":            plan.PersonID,
		"person":               plan.Person,
		"mappings_deleted":     nMap,
		"proposals_deleted":    nProp,
		"auto_matches_deleted": nAuto,
		"actor_id":             in.ActorID.String(),
	})
	if err != nil {
		return UnlinkResult{}, err
	}
	if _, err = db.New(tx).InsertDomainEvent(ctx, &db.InsertDomainEventParams{
		Type: EventSpeakerUnlinked, VideoID: in.VideoID, Data: body,
	}); err != nil {
		return UnlinkResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return UnlinkResult{}, err
	}
	return plan, nil
}

// ListVideoSpeakers is the get_video_speakers read of one video's current labels.
func ListVideoSpeakers(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) ([]VideoSpeaker, error) {
	if dbc == nil || dbc.Pool == nil || !videoID.Valid {
		return nil, ErrInvalidInput
	}
	state, err := Load(ctx, dbc.Queries(ctx), videoID)
	if err != nil {
		return nil, err
	}
	rows := make([]SpeakerLink, 0, len(state.Identities))
	scope := videoID.String()
	for label, identity := range state.Identities {
		kind := LinkMapping
		if identity.IsAuto {
			kind = LinkAuto
		}
		name := strings.TrimSpace(identity.DisplayName)
		if name == "" {
			name = strings.TrimSpace(identity.CreatorName)
		}
		rows = append(rows, SpeakerLink{
			VideoID: scope, Speaker: label, PersonID: strings.TrimSpace(identity.PersonID), PersonName: name, Kind: kind,
		})
	}
	return GetVideoSpeakers(rows, scope, speakerLabels(state.Turns)), nil
}

func loadSpeakerLinks(ctx context.Context, tx pgx.Tx, videoID pgtype.UUID) ([]SpeakerLink, error) {
	scope := videoID.String()
	mappings, err := querySpeakerLinks(ctx, tx, listSpeakerMappingsSQL, videoID, scope, LinkMapping)
	if err != nil {
		return nil, err
	}
	proposals, err := querySpeakerLinks(ctx, tx, listSpeakerProposalsSQL, videoID, scope, LinkProposal)
	if err != nil {
		return nil, err
	}
	autos, err := querySpeakerLinks(ctx, tx, listSpeakerAutoMatchesSQL, videoID, scope, LinkAuto)
	if err != nil {
		return nil, err
	}
	rows := make([]SpeakerLink, 0, len(mappings)+len(proposals)+len(autos))
	rows = append(rows, mappings...)
	rows = append(rows, proposals...)
	rows = append(rows, autos...)
	return rows, nil
}

func querySpeakerLinks(ctx context.Context, tx pgx.Tx, sql string, videoID pgtype.UUID, scope, kind string) ([]SpeakerLink, error) {
	rows, err := tx.Query(ctx, sql, videoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SpeakerLink
	for rows.Next() {
		var speaker, personID, personName string
		if err = rows.Scan(&speaker, &personID, &personName); err != nil {
			return nil, err
		}
		out = append(out, SpeakerLink{
			VideoID: scope, Speaker: strings.TrimSpace(speaker),
			PersonID: strings.TrimSpace(personID), PersonName: strings.TrimSpace(personName), Kind: kind,
		})
	}
	return out, rows.Err()
}

func execDelete(ctx context.Context, tx pgx.Tx, sql string, videoID pgtype.UUID, speaker string) (int, error) {
	tag, err := tx.Exec(ctx, sql, videoID, speaker)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func canonicalSpeaker(turns []analysistimeline.Turn, speaker string) (string, bool) {
	speaker = strings.TrimSpace(speaker)
	if speaker == "" {
		return "", false
	}
	for _, turn := range turns {
		label := strings.TrimSpace(turn.Speaker)
		if label != "" && strings.EqualFold(label, speaker) {
			return label, true
		}
	}
	return "", false
}

func speakerLabels(turns []analysistimeline.Turn) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0)
	for _, turn := range turns {
		label := strings.TrimSpace(turn.Speaker)
		if label == "" {
			continue
		}
		key := strings.ToLower(label)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, label)
	}
	return out
}

func sameSpeakerLabel(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func unlinkKind(kind string) bool {
	switch kind {
	case LinkMapping, LinkProposal, LinkAuto:
		return true
	default:
		return false
	}
}

func notePerson(result *UnlinkResult, rank int, row SpeakerLink, best *int) {
	id := strings.TrimSpace(row.PersonID)
	name := strings.TrimSpace(row.PersonName)
	if id == "" && name == "" {
		return
	}
	if *best != 0 && rank >= *best {
		return
	}
	*best = rank
	result.PersonID = id
	result.Person = name
}
