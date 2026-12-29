// Package speakeridentity stores manually confirmed names for diarized speakers.
package speakeridentity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

// Identity describes a confirmed name and optional links for one speaker label.
type Identity struct {
	Speaker     string `json:"speaker"`
	DisplayName string `json:"display_name,omitempty"`
	// PersonID is the linked person. Aliases are not stored on this struct.
	PersonID    string  `json:"person_id,omitempty"`
	CreatorID   string  `json:"creator_id,omitempty"`
	CreatorName string  `json:"creator_name,omitempty"`
	CreatorURL  string  `json:"creator_url,omitempty"`
	WikiTree    string  `json:"wiki_tree,omitempty"`
	WikiSlug    string  `json:"wiki_slug,omitempty"`
	WikiTitle   string  `json:"wiki_title,omitempty"`
	WikiURL     string  `json:"wiki_url,omitempty"`
	IsAuto      bool    `json:"is_auto,omitempty"`
	MatchScore  float64 `json:"match_score,omitempty"`
	MatchMargin float64 `json:"match_margin,omitempty"`
}

// State contains the current diarization version and mappings valid for it.
type State struct {
	Anonymous         []analysistimeline.Turn `json:"-"`
	SourceFingerprint string                  `json:"source_fingerprint"`
	TurnHash          string                  `json:"turn_hash"`
	Turns             []analysistimeline.Turn `json:"turns"`
	Identities        map[string]Identity     `json:"identities"`
}

// Label returns a confirmed identity or an anonymous identity for the raw label.
func (s State) Label(speaker string) Identity {
	speaker = strings.TrimSpace(speaker)
	if identity, ok := s.Identities[speaker]; ok {
		if identity.DisplayName == "" {
			switch {
			case identity.CreatorName != "":
				identity.DisplayName = identity.CreatorName
			case identity.WikiTitle != "":
				identity.DisplayName = identity.WikiTitle
			default:
				identity.DisplayName = speaker
			}
		}
		return identity
	}
	return Identity{Speaker: speaker, DisplayName: speaker}
}

// speakerTag is a stored name for one diarization label on one video version.
// The label string is not an identity: speaker_3 on another video is a different person.
type speakerTag struct {
	VideoID           string
	SourceFingerprint string
	TurnHash          string
	Speaker           string
	Identity          Identity
	Manual            bool
	Cleared           bool
}

func (t speakerTag) current(videoID, sourceFingerprint, turnHash string) bool {
	return videoID != "" && t.VideoID == videoID &&
		sourceFingerprint != "" && t.SourceFingerprint == sourceFingerprint &&
		turnHash != "" && t.TurnHash == turnHash
}

// identitiesForVideo keeps tags for this video's current diarization only.
// A matching speaker label on another video, channel, or older turn hash is ignored.
// A cleared manual tag still blocks a voice auto-match for that same label.
func identitiesForVideo(videoID, sourceFingerprint, turnHash string, turns []analysistimeline.Turn, tags []speakerTag) map[string]Identity {
	labels := make(map[string]bool, len(turns))
	for _, turn := range turns {
		if !turn.Pooled {
			labels[strings.TrimSpace(turn.Speaker)] = true
		}
	}
	out := make(map[string]Identity)
	manual := make(map[string]bool)
	for _, tag := range tags {
		if !tag.Manual || !tag.current(videoID, sourceFingerprint, turnHash) || !labels[tag.Speaker] {
			continue
		}
		manual[tag.Speaker] = true
		if tag.Cleared {
			continue
		}
		out[tag.Speaker] = tag.Identity
	}
	for _, tag := range tags {
		if tag.Manual || manual[tag.Speaker] || !labels[tag.Speaker] || !tag.current(videoID, sourceFingerprint, turnHash) {
			continue
		}
		out[tag.Speaker] = tag.Identity
	}
	return out
}

// Load returns mappings whose source fingerprint and turn hash match current diarization.
func Load(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (State, error) {
	state := State{Identities: map[string]Identity{}, Turns: []analysistimeline.Turn{}}
	current, err := q.GetSpeakerTurns(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return State{}, err
	}
	state.SourceFingerprint = current.SourceFingerprint
	state.TurnHash = current.TurnHash
	if err := json.Unmarshal(current.Turns, &state.Turns); err != nil {
		return State{}, fmt.Errorf("decode diarized speaker turns: %w", err)
	}
	if err := analysistimeline.Validate(&analysistimeline.Timeline{Turns: state.Turns}); err != nil {
		return State{}, fmt.Errorf("validate diarized speaker turns: %w", err)
	}
	if current.SourceFingerprint == "" || current.TurnHash == "" {
		return state, nil
	}
	rows, err := q.ListVideoSpeakerIdentities(ctx, &db.ListVideoSpeakerIdentitiesParams{
		VideoID: videoID, SourceFingerprint: current.SourceFingerprint, TurnHash: current.TurnHash,
	})
	if err != nil {
		return State{}, err
	}
	autoRows, err := q.ListValidVoiceAutoMatches(ctx, &db.ListValidVoiceAutoMatchesParams{
		VideoID: videoID, SourceFingerprint: current.SourceFingerprint, TurnHash: current.TurnHash,
	})
	if err != nil {
		return State{}, err
	}
	scope := videoScopeID(videoID)
	tags := make([]speakerTag, 0, len(rows)+len(autoRows))
	for _, row := range rows {
		identity, cleared := identityFromManualRow(row)
		tags = append(tags, speakerTag{
			VideoID: scope, SourceFingerprint: current.SourceFingerprint, TurnHash: current.TurnHash,
			Speaker: row.Speaker, Identity: identity, Manual: true, Cleared: cleared,
		})
	}
	for _, row := range autoRows {
		tags = append(tags, speakerTag{
			VideoID: scope, SourceFingerprint: current.SourceFingerprint, TurnHash: current.TurnHash,
			Speaker: row.Speaker, Identity: identityFromAutoRow(row),
		})
	}
	state.Identities = identitiesForVideo(scope, current.SourceFingerprint, current.TurnHash, state.Turns, tags)
	return state, nil
}

func videoScopeID(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return id.String()
}

func identityFromManualRow(row *db.ListVideoSpeakerIdentitiesRow) (Identity, bool) {
	cleared := row.DisplayName == "" && !row.CreatorID.Valid && !row.PersonID.Valid && row.WikiTree == nil && row.WikiSlug == nil
	identity := Identity{Speaker: row.Speaker, DisplayName: row.DisplayName}
	if row.PersonID.Valid {
		identity.PersonID = row.PersonID.String()
	}
	if row.PersonName != nil && strings.TrimSpace(*row.PersonName) != "" {
		identity.CreatorName = strings.TrimSpace(*row.PersonName)
	} else if row.CreatorName != nil {
		identity.CreatorName = *row.CreatorName
	}
	if row.WikiTitle != nil {
		identity.WikiTitle = *row.WikiTitle
	}
	if row.CreatorID.Valid {
		identity.CreatorID = row.CreatorID.String()
		identity.CreatorURL = "/creators/" + identity.CreatorID
	}
	if row.WikiTree != nil && row.WikiSlug != nil {
		identity.WikiTree = *row.WikiTree
		identity.WikiSlug = *row.WikiSlug
		identity.WikiURL = "/wiki/" + url.PathEscape(identity.WikiTree) + "/" + url.PathEscape(identity.WikiSlug)
	}
	return identity, cleared
}

func identityFromAutoRow(row *db.ListValidVoiceAutoMatchesRow) Identity {
	name := strings.TrimSpace(row.PersonName)
	personID := ""
	if row.PersonID.Valid {
		personID = row.PersonID.String()
	}
	return Identity{
		Speaker: row.Speaker, DisplayName: name, CreatorName: name, PersonID: personID,
		IsAuto: true, MatchScore: row.Score, MatchMargin: row.Margin,
	}
}

// SpeakersInRange returns every distinct speaker with a turn overlapping the range.
func SpeakersInRange(turns []analysistimeline.Turn, start, end float64) []string {
	if end <= start {
		return []string{}
	}
	set := map[string]struct{}{}
	for _, turn := range turns {
		label := strings.TrimSpace(turn.Speaker)
		if !turn.Pooled && label != "" && turn.Start < end && turn.End > start {
			set[label] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for label := range set {
		out = append(out, label)
	}
	sort.Strings(out)
	return out
}

// AttributeSpeakers delegates cue attribution to the shared timeline overlap logic.
func AttributeSpeakers(cues []analysistimeline.Cue, turns []analysistimeline.Turn) []analysistimeline.Cue {
	return analysistimeline.AttributeSpeakers(cues, turns)
}

// SaveInput contains a manually confirmed mapping for an exact diarization version.
type SaveInput struct {
	VideoID           pgtype.UUID
	ExpectedTenantID  pgtype.UUID
	SourceFingerprint string
	TurnHash          string
	Speaker           string
	DisplayName       string
	CreatorID         pgtype.UUID
	PersonID          pgtype.UUID
	VoiceEligibility  string
	WikiTree          string
	WikiSlug          string
	ActorID           pgtype.UUID
}

// ErrStale indicates that the diarization changed after the caller loaded the mapping form.
var ErrStale = errors.New("speaker diarization changed")

// ErrInvalidSpeaker indicates that a label is absent from current diarized turns.
var ErrInvalidSpeaker = errors.New("speaker label is not present in current diarization")

// ErrInvalidReference indicates an unknown or out-of-scope creator or wiki page.
var ErrInvalidReference = errors.New("speaker identity reference is invalid")

// ErrInvalidInput indicates malformed or overlong identity fields.
var ErrInvalidInput = errors.New("speaker identity input is invalid")

// Save persists a mapping only while its exact diarization version remains current.
// The speaker_turns row lock serializes this write with diarization replacement.
func Save(ctx context.Context, dbc *db.DatabaseConnection, in SaveInput) (State, error) {
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return State{}, err
	}
	defer tx.Rollback(ctx)

	if err := saveInTx(ctx, db.New(tx), in, false); err != nil {
		return State{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return State{}, err
	}
	return Load(ctx, dbc.Queries(ctx), in.VideoID)
}

// SavePersonInTx applies a person edit in the caller's transaction so that
// color, identity and enrollment succeed together. The person editor leaves
// creator links untouched and allows an explicitly blank display name.
func SavePersonInTx(ctx context.Context, tx pgx.Tx, in SaveInput) error {
	return saveInTx(ctx, db.New(tx), in, true)
}

func saveInTx(ctx context.Context, q *db.Queries, in SaveInput, personOnly bool) error {
	in.SourceFingerprint = strings.TrimSpace(in.SourceFingerprint)
	in.TurnHash = strings.TrimSpace(in.TurnHash)
	in.Speaker = strings.TrimSpace(in.Speaker)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.WikiTree, in.WikiSlug = CompleteWikiLink(in.WikiTree, in.WikiSlug)
	if !in.VideoID.Valid || !in.ActorID.Valid || in.SourceFingerprint == "" || in.TurnHash == "" || in.Speaker == "" || utf8.RuneCountInString(in.Speaker) > 100 || utf8.RuneCountInString(in.DisplayName) > 120 || utf8.RuneCountInString(in.WikiSlug) > 200 {
		return ErrInvalidInput
	}
	if in.WikiTree != "" && !allowedWikiTree(in.WikiTree) {
		return ErrInvalidInput
	}

	if in.ExpectedTenantID.Valid {
		tenant, tenantErr := q.LockSpeakerIdentityVideoTenant(ctx, in.VideoID)
		if errors.Is(tenantErr, pgx.ErrNoRows) {
			return ErrStale
		}
		if tenantErr != nil {
			return tenantErr
		}
		if tenant != in.ExpectedTenantID {
			return ErrInvalidReference
		}
	}
	current, err := q.LockSpeakerIdentityTurns(ctx, in.VideoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	if current.SourceFingerprint != in.SourceFingerprint || current.TurnHash != in.TurnHash || current.SourceFingerprint == "" || current.TurnHash == "" {
		return ErrStale
	}
	var turns []analysistimeline.Turn
	if err := json.Unmarshal(current.Turns, &turns); err != nil {
		return fmt.Errorf("decode diarized speaker turns: %w", err)
	}
	if err := analysistimeline.Validate(&analysistimeline.Timeline{Turns: turns}); err != nil {
		return fmt.Errorf("validate diarized speaker turns: %w", err)
	}
	present := false
	for _, turn := range turns {
		if !turn.Pooled && strings.TrimSpace(turn.Speaker) == in.Speaker {
			present = true
			break
		}
	}
	if !present {
		return ErrInvalidSpeaker
	}

	if in.PersonID.Valid {
		personName, err := q.IdentitySave(ctx, in.PersonID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidReference
		}
		if err != nil {
			return err
		}
		if !personOnly && in.DisplayName == "" {
			in.DisplayName = strings.TrimSpace(personName)
		}
	}
	if in.CreatorID.Valid {
		if _, err := q.GetCreator(ctx, in.CreatorID); errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidReference
		} else if err != nil {
			return err
		}
	}
	var wikiTenant pgtype.UUID
	var wikiTree, wikiSlug *string
	if in.WikiTree != "" {
		tenant, err := q.GetSpeakerIdentityVideoTenant(ctx, in.VideoID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidReference
		}
		if err != nil {
			return err
		}
		page, err := q.GetSpeakerIdentityWikiPage(ctx, &db.GetSpeakerIdentityWikiPageParams{
			TenantID: tenant, Tree: in.WikiTree, Slug: in.WikiSlug,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidReference
		}
		if err != nil {
			return err
		}
		if in.CreatorID.Valid && (!page.CreatorID.Valid || page.CreatorID != in.CreatorID) {
			return ErrInvalidReference
		}
		wikiTenant = tenant
		wikiTree = &in.WikiTree
		wikiSlug = &in.WikiSlug
	}

	if personOnly {
		err = q.SpeakerIdentitySaveSpeakerPersonIdentity2(ctx, &db.SpeakerIdentitySaveSpeakerPersonIdentity2Params{
			VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash,
			Speaker: in.Speaker, DisplayName: in.DisplayName, PersonID: in.PersonID,
			WikiTenantID: wikiTenant, WikiTree: wikiTree, WikiSlug: wikiSlug, ActorID: in.ActorID,
		})
	} else {
		err = q.UpsertVideoSpeakerIdentity(ctx, &db.UpsertVideoSpeakerIdentityParams{
			VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash,
			Speaker: in.Speaker, DisplayName: in.DisplayName, CreatorID: in.CreatorID, PersonID: in.PersonID,
			WikiTenantID: wikiTenant, WikiTree: wikiTree, WikiSlug: wikiSlug, ActorID: in.ActorID,
		})
	}
	if err != nil {
		return err
	}
	return autoEnrollVoice(ctx, q, in, turns)
}

// CompleteWikiLink returns a wiki tree and slug only when both are present.
// A tree without a slug, or a slug without a tree, is not a wiki link.
func CompleteWikiLink(tree, slug string) (string, string) {
	tree = strings.TrimSpace(tree)
	slug = strings.TrimSpace(slug)
	if tree == "" || slug == "" {
		return "", ""
	}
	return tree, slug
}

func allowedWikiTree(tree string) bool {
	switch tree {
	case "creator", "channel", "clipping", "topic":
		return true
	default:
		return false
	}
}
