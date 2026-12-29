package content

import (
	"context"
	"encoding/json"
	"errors"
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
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func peoplePageNumber(raw string) int {
	n, _ := strconv.Atoi(raw)
	if n < 1 {
		return 1
	}
	if n > 1000 {
		return 1000
	}
	return n
}
func peopleTenant(c echo.Context) pgtype.UUID {
	if common.DenyUnscopedLibrary(c) {
		return pgtype.UUID{Bytes: [16]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255}, Valid: true}
	}
	if actor := common.ActorFrom(c); actor != nil && strings.TrimSpace(actor.TenantID) != "" {
		id := db.ParseTenant(actor.TenantID)
		if id.Valid {
			return id
		}
		return pgtype.UUID{Bytes: [16]byte{255}, Valid: true}
	}
	return pgtype.UUID{Valid: true}
}

func normalizePersonEvidenceFilter(value string) string {
	switch value {
	case "face", "voice", "manual":
		return value
	default:
		return ""
	}
}

func filterPersonVideos(videos []templates.PersonVideo, filter string) []templates.PersonVideo {
	if filter == "" {
		return videos
	}
	want := map[string]string{"face": "Face", "voice": "Voice match", "manual": "Manual"}[filter]
	out := make([]templates.PersonVideo, 0, len(videos))
	for _, video := range videos {
		matches := video.Speakers[:0]
		for _, evidence := range video.Speakers {
			if evidence.Kind == want {
				matches = append(matches, evidence)
			}
		}
		if len(matches) > 0 {
			video.Speakers = matches
			out = append(out, video)
		}
	}
	return out
}

func limitPeopleMergeOptions(options []templates.PersonDirectory, selectedID string) ([]templates.PersonDirectory, bool) {
	const limit = 12
	if len(options) <= limit {
		return options, false
	}
	out := append([]templates.PersonDirectory(nil), options[:limit]...)
	if selectedID != "" {
		selected := -1
		for i := range options {
			if options[i].ID == selectedID {
				selected = i
				break
			}
		}
		if selected >= limit {
			out[limit-1] = options[selected]
		}
	}
	return out, true
}
func excludeSimilarMergeOptions(options []templates.PersonDirectory, groups []templates.PersonMergeCandidateGroup) []templates.PersonDirectory {
	ids := make(map[string]struct{})
	for _, group := range groups {
		for _, candidate := range group.Candidates {
			ids[candidate.Person.ID] = struct{}{}
		}
	}
	out := make([]templates.PersonDirectory, 0, len(options))
	for _, option := range options {
		if _, found := ids[option.ID]; !found {
			out = append(out, option)
		}
	}
	return out
}

func loadSimilarPersonCandidates(ctx context.Context, dbc *db.DatabaseConnection, sourceID pgtype.UUID, tenant pgtype.UUID, access func(string) bool) ([]templates.PersonMergeCandidateGroup, error) {
	if dbc == nil || dbc.Pool == nil || !sourceID.Valid {
		return nil, nil
	}
	rows, err := sqlcQueries(dbc.Pool).PeopleHubLoadSimilarPersonCandidatesArgs(ctx, sourceID, tenant)
	if err != nil {
		return nil, err
	}
	var models []string
	for _, sqlcRow := range rows {
		var model, videoID string
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&model, sqlcRow.ModelID); err != nil {
				return err
			}
			if err := sqlcAssign(&videoID, sqlcRow.SVideoID); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		if access != nil && !access(videoID) {
			return nil, nil
		}
		if len(models) == 0 || models[len(models)-1] != model {
			models = append(models, model)
		}
	}
	if err != nil {
		return nil, err
	}
	groups := make([]templates.PersonMergeCandidateGroup, 0, len(models))
	for _, model := range models {
		candidates, err := dbc.Queries(ctx).SimilarPeopleForPerson(ctx, &db.SimilarPeopleForPersonParams{PersonID: sourceID, TenantID: tenant, ModelID: model})
		if err != nil {
			return nil, err
		}
		group := templates.PersonMergeCandidateGroup{Model: model}
		for _, candidate := range candidates {
			personID := candidate.PersonID.String()
			if personID == sourceID.String() {
				continue
			}
			personRows, err := listPeopleDirectoryPageFilter(ctx, dbc, "", candidate.PersonID, tenant, 0, "", access)
			if err != nil {
				return nil, err
			}
			if len(personRows) != 1 {
				continue
			}
			if access != nil {
				readable := 0
				for _, videoID := range personRows[0].AppearanceVideoIDs {
					if access(videoID) {
						readable++
					}
				}
				if readable == 0 || readable != len(personRows[0].AppearanceVideoIDs) {
					continue
				}
			}
			group.Candidates = append(group.Candidates, templates.PersonMergeCandidate{Person: personRows[0], Distance: candidate.Distance})
		}
		if len(group.Candidates) > 0 {
			groups = append(groups, group)
		}
	}
	return groups, nil
}

func HandlePersonPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, username, err := appearanceActor(c, sm, false)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		tenant := peopleTenant(c)
		ctx := c.Request().Context()
		directoryFilter := ""
		if c.QueryParam("hidden") == "1" {
			directoryFilter = "hidden"
		}
		peopleRows, err := listPeopleDirectoryPageFilter(ctx, dbc, "", id, tenant, 0, directoryFilter, peopleVideoReadAccess(c))
		if err != nil {
			return echo.NewHTTPError(500, "could not load person")
		}
		if len(peopleRows) != 1 {
			if dbc != nil && dbc.Pool != nil && tenant.Bytes != [16]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255} {
				var mergedInto string
				if queryErr := func() error {
					v, err := sqlcQueries(dbc.Pool).PeopleHubHandlePersonPageArgs(ctx, id)
					if err != nil {
						return err
					}
					if err = sqlcAssign(&mergedInto, v); err != nil {
						return err
					}
					return nil
				}(); queryErr == nil && mergedInto != "" {
					return c.Redirect(http.StatusFound, "/people/"+mergedInto)
				}
			}
			return echo.NewHTTPError(404, "person not found")
		}
		personRecord, err := people.NewStore(dbc).Get(ctx, id.String())
		if err != nil {
			return echo.NewHTTPError(500, "could not load person aliases")
		}
		view := templates.PersonHub{Person: peopleRows[0], Page: peoplePageNumber(c.QueryParam("page")), RefPage: peoplePageNumber(c.QueryParam("refs_page"))}
		view.EvidenceFilter = normalizePersonEvidenceFilter(c.QueryParam("evidence"))
		management := c.QueryParam("section") == "management"
		if management || c.QueryParam("merge_open") == "1" || c.QueryParam("merge_target") != "" || c.QueryParam("voice_preview_video_id") != "" || view.RefPage > 1 || c.QueryParam("voice_notice") != "" || c.QueryParam("voice_error") != "" {
			view.ManagementLoaded = true
			view.MergeSearch = strings.TrimSpace(c.QueryParam("merge_search"))
			view.MergeOpen = c.QueryParam("merge_open") == "1"
			view.MergeOptions, err = listPeopleDirectoryAll(ctx, dbc, view.MergeSearch, pgtype.UUID{}, tenant, "", peopleVideoReadAccess(c))
			if err != nil {
				return echo.NewHTTPError(500, "could not load merge targets")
			}
			if targetID := strings.TrimSpace(c.QueryParam("merge_target")); targetID != "" {
				target, parseErr := uuid.Parse(targetID)
				if parseErr != nil || target.String() == id.String() {
					return echo.NewHTTPError(http.StatusBadRequest, "invalid merge target")
				}
				keeper, getErr := people.NewStore(dbc).Get(ctx, target.String())
				if getErr != nil {
					return echo.NewHTTPError(http.StatusNotFound, "merge target not found")
				}
				if err := authorizeBatchMergePeople(c, dbc, common.ActorFrom(c), []string{id.String()}, target.String()); err != nil {
					return err
				}
				result, mergeErr := people.NewStore(dbc).MergePeople(ctx, id.String(), target.String(), true)
				if mergeErr != nil {
					return echo.NewHTTPError(http.StatusConflict, "could not preview the person merge")
				}
				view.MergeTarget = target.String()
				view.MergeResult = &templates.PersonMergeSummary{
					TargetID: keeper.ID, TargetName: keeper.Name, DryRun: true,
					Aliases: result.AliasCount, Shows: result.ShowCount, Identities: result.IdentityCount,
					FaceAssignments: result.FaceAssignmentCount, VoiceReferences: result.ReferenceCount,
					WikiPages: result.ArchivedWikiPages, ProfileConflicts: result.ProfileConflicts,
					ReferenceConflicts: result.ReferenceConflicts, MatchConflicts: result.MatchConflicts,
					ProposalConflicts: result.ProposalConflicts, CampaignConflicts: result.CampaignConflicts,
				}
				view.MergeOpen = true
			}
			view.MergeOptions, view.MergeOptionsLimited = limitPeopleMergeOptions(view.MergeOptions, view.MergeTarget)
			view.PossibleMatches, err = loadSimilarPersonCandidates(ctx, dbc, id, tenant, peopleVideoReadAccess(c))
			if err != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, "could not load possible matches")
			}
			preview := PersonVoicePreviewQuery{
				VideoID:           c.QueryParam("voice_preview_video_id"),
				Speaker:           c.QueryParam("voice_preview_speaker"),
				SourceFingerprint: c.QueryParam("voice_preview_source_fingerprint"),
				TurnHash:          c.QueryParam("voice_preview_turn_hash"),
				Eligibility:       c.QueryParam("voice_preview_eligibility"),
			}
			reviewOffset, _ := strconv.Atoi(c.QueryParam("review_offset"))
			view.VoicePanel, view.ReviewPanel, err = LoadPersonVoicePanels(ctx, dbc, id, tenant, common.ActorFrom(c), preview, c.QueryParam("voice_notice"), c.QueryParam("voice_error"), reviewOffset)
			if err != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, "could not load voice tools")
			}
			view.References, err = loadPersonReferences(ctx, dbc, id, tenant, (view.RefPage-1)*50)
			if err != nil {
				return echo.NewHTTPError(500, "could not load voice references")
			}
			view.RefMore = len(view.References) > 50
			if view.RefMore {
				view.References = view.References[:50]
			}
		}
		for _, alias := range personRecord.Aliases {
			view.Person.AliasDetails = append(view.Person.AliasDetails, templates.PersonAlias{Name: alias.Name, Offensive: alias.Offensive})
		}
		view.ShowOptions, err = loadPersonShowOptions(c, dbc)
		if err != nil {
			return echo.NewHTTPError(500, "could not load shows")
		}
		view.ShowLinkError = personShowNotice(c.QueryParam("show_error"))
		if c.QueryParam("show_linked") == "1" {
			view.ShowLinkNotice = "Show linked. Existing associations are unchanged."
		}
		if !management {
			view.Videos, err = loadPersonAppearances(ctx, dbc, id, tenant, 0)
			if err != nil {
				return echo.NewHTTPError(500, "could not load appearances")
			}
			if canRead := peopleVideoReadAccess(c); canRead != nil {
				visible := view.Videos[:0]
				for _, video := range view.Videos {
					if canRead(video.ID) {
						visible = append(visible, video)
					}
				}
				view.Videos = visible
			}
			view.Videos = filterPersonVideos(view.Videos, view.EvidenceFilter)
			view.Person.Appearances = int64(len(view.Videos))
			videoOffset := (view.Page - 1) * 20
			if videoOffset >= len(view.Videos) {
				view.Videos = []templates.PersonVideo{}
				view.More = false
			} else {
				pageEnd := videoOffset + 20
				view.More = len(view.Videos) > pageEnd
				view.Videos = view.Videos[videoOffset:min(pageEnd, len(view.Videos))]
			}
			if err := hydratePersonVideoTurns(ctx, dbc, view.Videos); err != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, "could not load appearance timestamps")
			}
		}
		if guards := plugin.Guards(); guards != nil {
			actor := common.ActorFrom(c)
			allowed := map[string]bool{}
			canRead := func(id string) bool {
				if value, seen := allowed[id]; seen {
					return value
				}
				value := guards.Allow(ctx, actor, plugin.ActionVideoRead, id)
				allowed[id] = value
				return value
			}
			refs := view.References[:0]
			for _, ref := range view.References {
				if canRead(ref.VideoID) {
					refs = append(refs, ref)
				}
			}
			view.References = refs
		}
		if view.ManagementLoaded {
			view.Finder, err = loadAppearanceFinder(c, dbc, user, id.String(), view.Person.Name, c.Request().URL.RequestURI())
			if err != nil {
				return echo.NewHTTPError(500, "could not load matching scopes")
			}
		}
		if management {
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonManagement(view))
		}
		return templates.PersonHubPage(view, username).Render(ctx, c.Response())
	}
}

func HandlePersonRename(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return personAliasMutation(sm, dbc)
}

func HandlePersonAliasAdd(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		name := strings.TrimSpace(c.FormValue("alias"))
		offensive := c.FormValue("offensive") == "true" || c.FormValue("offensive") == "on"
		_, err = people.NewStore(dbc).AddAlias(c.Request().Context(), id.String(), name, offensive, false)
		if err != nil {
			return renderPersonAliasError(c, dbc, id, "Could not save alias.", name, offensive)
		}
		return renderPersonAliases(c, dbc, id)
	}
}

func HandlePersonAliasRemove(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		_, err = people.NewStore(dbc).RemoveAlias(c.Request().Context(), id.String(), c.FormValue("alias"), false)
		if err != nil {
			return renderPersonAliasError(c, dbc, id, "Could not remove that alias.", "", false)
		}
		return renderPersonAliases(c, dbc, id)
	}
}

func personAliasMutation(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if err := authorizePersonMutation(c, dbc, id); err != nil {
			return err
		}
		if c.FormValue("return") == "inline" {
			return handlePersonQuickName(c, dbc, id)
		}
		name, err := normalizePersonName(c.FormValue("name"))
		if err != nil {
			if c.FormValue("return") == "people" {
				return c.Redirect(http.StatusSeeOther, "/people?name_error=1")
			}
			return renderPersonHeaderError(c, dbc, id, err.Error(), c.FormValue("name"))
		}
		var existingID string
		lookupErr := dbc.Pool.QueryRow(c.Request().Context(), `SELECT id::text FROM people WHERE lower(btrim(name))=lower($1) AND id<>$2 AND NOT hidden AND merged_into IS NULL LIMIT 1`, name, id).Scan(&existingID)
		if lookupErr == nil {
			query := url.Values{"merge_search": {name}, "merge_target": {existingID}, "merge_open": {"1"}}
			if c.FormValue("hidden") == "true" {
				query.Set("hidden", "1")
			}
			return c.Redirect(http.StatusSeeOther, "/people/"+id.String()+"?"+query.Encode()+"#person-merge")
		}
		if !errors.Is(lookupErr, pgx.ErrNoRows) {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not check existing people")
		}
		if _, err = people.NewStore(dbc).Update(c.Request().Context(), id.String(), &name, nil, false); err != nil {
			return renderPersonHeaderError(c, dbc, id, "Could not rename person.", c.FormValue("name"))
		}
		if c.FormValue("return") == "people" {
			return c.Redirect(http.StatusSeeOther, "/people")
		}
		rows, err := listPeopleDirectoryPage(c.Request().Context(), dbc, "", id, peopleTenant(c), 0)
		if err != nil || len(rows) != 1 {
			return echo.NewHTTPError(500, "could not load person")
		}
		personRecord, err := people.NewStore(dbc).Get(c.Request().Context(), id.String())
		if err != nil {
			return echo.NewHTTPError(500, "could not load aliases")
		}
		for _, alias := range personRecord.Aliases {
			rows[0].AliasDetails = append(rows[0].AliasDetails, templates.PersonAlias{Name: alias.Name, Offensive: alias.Offensive})
		}
		view := templates.PersonHub{Person: rows[0]}
		common.SetSSEHeaders(c)
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonHeader(view), datastar.WithSelectorID("person-header"))
	}
}

func renderPersonHeaderError(c echo.Context, dbc *db.DatabaseConnection, id pgtype.UUID, notice, input string) error {
	filter := ""
	if c.FormValue("hidden") == "true" {
		filter = "hidden"
	}
	rows, err := listPeopleDirectoryPageFilter(c.Request().Context(), dbc, "", id, peopleTenant(c), 0, filter)
	if err != nil || len(rows) != 1 {
		return echo.NewHTTPError(404, "person not found")
	}
	record, err := people.NewStore(dbc).Get(c.Request().Context(), id.String())
	if err != nil {
		return echo.NewHTTPError(404, "person not found")
	}
	for _, a := range record.Aliases {
		rows[0].AliasDetails = append(rows[0].AliasDetails, templates.PersonAlias{Name: a.Name, Offensive: a.Offensive})
	}
	rows[0].EditNotice, rows[0].EditName, rows[0].EditNameSet = notice, input, true
	common.SetSSEHeaders(c)
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonHeader(templates.PersonHub{Person: rows[0]}), datastar.WithSelectorID("person-header"))
}

func renderPersonAliasError(c echo.Context, dbc *db.DatabaseConnection, id pgtype.UUID, notice, input string, offensive bool) error {
	person, err := people.NewStore(dbc).Get(c.Request().Context(), id.String())
	if err != nil {
		return echo.NewHTTPError(404, "person not found")
	}
	model := templates.PersonDirectory{ID: person.ID, Name: person.Name, AliasNotice: notice, AliasInput: input, AliasOffensive: offensive}
	for _, a := range person.Aliases {
		model.AliasDetails = append(model.AliasDetails, templates.PersonAlias{Name: a.Name, Offensive: a.Offensive})
	}
	common.SetSSEHeaders(c)
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonAliasEditor(model), datastar.WithSelectorID("person-aliases"))
}

func renderPersonAliases(c echo.Context, dbc *db.DatabaseConnection, id pgtype.UUID) error {
	person, err := people.NewStore(dbc).Get(c.Request().Context(), id.String())
	if err != nil {
		return echo.NewHTTPError(404, "person not found")
	}
	model := templates.PersonDirectory{ID: person.ID, Name: person.Name}
	for _, alias := range person.Aliases {
		model.AliasDetails = append(model.AliasDetails, templates.PersonAlias{Name: alias.Name, Offensive: alias.Offensive})
	}
	common.SetSSEHeaders(c)
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonAliasEditor(model), datastar.WithSelectorID("person-aliases"))
}

const personReferencesSQL = `
SELECT r.id::text,r.video_id::text,v.title,r.speaker,p.enabled,p.eligibility,
 (st.video_id IS NOT NULL AND i.person_id=p.person_id) IS TRUE,
 COALESCE(e.usable,false),COALESCE(e.speech,0)::float8,st.turns
FROM voice_profiles p JOIN voice_profile_references r ON r.profile_id=p.id JOIN videos v ON v.id=r.video_id
LEFT JOIN speaker_turns st ON st.video_id=r.video_id AND st.source_fingerprint=r.source_fingerprint AND st.turn_hash=r.turn_hash
LEFT JOIN video_speaker_identities i ON i.video_id=r.video_id AND i.source_fingerprint=r.source_fingerprint AND i.turn_hash=r.turn_hash AND i.speaker=r.speaker
LEFT JOIN LATERAL(SELECT bool_or(sample_count>=3 AND speech_seconds>=12) AS usable,max(speech_seconds) AS speech FROM voice_reference_embeddings WHERE reference_id=r.id)e ON true
WHERE p.person_id=$1 AND p.tenant_id=$2 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
ORDER BY r.created_at DESC,r.id LIMIT 51 OFFSET $3`

func loadPersonReferences(ctx context.Context, dbc *db.DatabaseConnection, id, tenant pgtype.UUID, offset int) ([]templates.PersonVoiceReference, error) {
	rows, err := sqlcQueries(dbc.Pool).PersonReferencesArgs(ctx, id, tenant, offset)
	if err != nil {
		return nil, err
	}
	var out []templates.PersonVoiceReference
	for _, sqlcRow := range rows {
		var r templates.PersonVoiceReference
		var current, usable bool
		var turns []byte
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&r.ID, sqlcRow.RID); err != nil {
				return err
			}
			if err := sqlcAssign(&r.VideoID, sqlcRow.RVideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&r.Title, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&r.Speaker, sqlcRow.Speaker); err != nil {
				return err
			}
			if err := sqlcAssign(&r.Enabled, sqlcRow.Enabled); err != nil {
				return err
			}
			if err := sqlcAssign(&r.Eligibility, sqlcRow.Eligibility); err != nil {
				return err
			}
			if err := sqlcAssign(&current, sqlcRow.Column7); err != nil {
				return err
			}
			if err := sqlcAssign(&usable, sqlcRow.Usable); err != nil {
				return err
			}
			if err := sqlcAssign(&r.SpeechSeconds, sqlcRow.Column9); err != nil {
				return err
			}
			if err := sqlcAssign(&turns, sqlcRow.Turns); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		r.State = "Stale"
		r.Start = -1
		if current {
			r.State = "Pending"
			if usable {
				r.State = "Usable"
			}
			r.Start = firstPersonTurn(turns, r.Speaker)
		}
		out = append(out, r)
	}
	return out, err
}

// Restrict to stored, current mappings. Manual assertions override voice inference.
// Pick only 21 videos before loading their turn JSON, once per video.
const personAppearancesSQL = `
WITH matches AS MATERIALIZED (
 SELECT i.video_id,i.speaker,'Manual' AS kind,0::float8 AS score,NULL::float8 AS start,''::text AS observation_id,''::text AS assignment FROM video_speaker_identities i
 JOIN speaker_turns st ON st.video_id=i.video_id AND st.source_fingerprint=i.source_fingerprint AND st.turn_hash=i.turn_hash
 JOIN videos v ON v.id=i.video_id
 WHERE i.person_id=$1 AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
 UNION ALL
 SELECT m.video_id,m.speaker,'Voice match',m.score,NULL::float8,'','' FROM voice_profiles p JOIN voice_auto_matches m ON m.profile_id=p.id
 JOIN speaker_turns st ON st.video_id=m.video_id AND st.source_fingerprint=m.source_fingerprint AND st.turn_hash=m.turn_hash JOIN videos v ON v.id=m.video_id
 WHERE p.person_id=$1 AND p.tenant_id=$2 AND p.enabled AND p.eligibility IN ('public_figure','consented') AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
 AND NOT EXISTS(SELECT 1 FROM video_speaker_identities i WHERE i.video_id=m.video_id AND i.source_fingerprint=m.source_fingerprint AND i.turn_hash=m.turn_hash AND i.speaker=m.speaker)
 AND NOT EXISTS(SELECT 1 FROM speaker_match_proposals x WHERE x.video_id=m.video_id AND x.source_fingerprint=m.source_fingerprint AND x.turn_hash=m.turn_hash AND x.speaker=m.speaker AND x.person_id=p.person_id)
 AND NOT EXISTS(SELECT 1 FROM speaker_match_rejections r WHERE r.video_id=m.video_id AND r.source_fingerprint=m.source_fingerprint AND r.turn_hash=m.turn_hash AND r.speaker=m.speaker AND r.person_id=p.person_id)
 AND EXISTS(SELECT 1 FROM voice_profile_references r JOIN videos seed ON seed.id=r.video_id JOIN speaker_turns rst ON rst.video_id=r.video_id AND rst.source_fingerprint=r.source_fingerprint AND rst.turn_hash=r.turn_hash JOIN video_speaker_identities ri ON ri.video_id=r.video_id AND ri.source_fingerprint=r.source_fingerprint AND ri.turn_hash=r.turn_hash AND ri.speaker=r.speaker AND ri.person_id=p.person_id JOIN voice_reference_embeddings e ON e.reference_id=r.id AND e.model_fingerprint=m.model_fingerprint AND e.sample_count>=3 AND e.speech_seconds>=12 WHERE r.profile_id=p.id AND COALESCE(seed.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2)
 UNION ALL
 SELECT s.video_id,'Face observation'::text,'Face',f.score,f.sample_ts,f.id::text,f.assignment
 FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id AND s.active AND s.status='succeeded' JOIN videos v ON v.id=s.video_id
 WHERE f.person_id=$1 AND f.eligible AND NOT f.dismissed AND v.deleted_at IS NULL
 AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2
), selected AS MATERIALIZED (
 SELECT v.id,v.title,v.created_at,v.duration_seconds FROM videos v WHERE EXISTS(SELECT 1 FROM matches m WHERE m.video_id=v.id) ORDER BY v.created_at DESC,v.id
), labels AS (
 SELECT m.video_id,jsonb_agg(jsonb_build_object('speaker',m.speaker,'kind',m.kind,'score',m.score,'start',m.start,'observation_id',m.observation_id,'assignment',m.assignment) ORDER BY m.kind,m.speaker,m.start) AS labels FROM matches m JOIN selected s ON s.id=m.video_id GROUP BY m.video_id
)
SELECT s.id::text,s.title,s.duration_seconds,l.labels FROM selected s JOIN labels l ON l.video_id=s.id ORDER BY s.created_at DESC,s.id`

func loadPersonAppearances(ctx context.Context, dbc *db.DatabaseConnection, id, tenant pgtype.UUID, _ int) ([]templates.PersonVideo, error) {
	rows, err := sqlcQueries(dbc.Pool).PersonAppearancesArgs(ctx, id, tenant)
	if err != nil {
		return nil, err
	}
	var out []templates.PersonVideo
	for _, sqlcRow := range rows {
		var v templates.PersonVideo
		var labels []byte
		if err = func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&v.ID, sqlcRow.SID); err != nil {
				return err
			}
			if err := sqlcAssign(&v.Title, sqlcRow.Title); err != nil {
				return err
			}
			v.DurationSeconds = sqlcRow.DurationSeconds
			if err := sqlcAssign(&labels, sqlcRow.Labels); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(labels, &v.Speakers); err != nil {
			return nil, err
		}
		for i := range v.Speakers {
			if v.Speakers[i].Kind != "Face" {
				v.Speakers[i].Start = -1
			}
		}
		out = append(out, v)
	}
	return out, err
}

func hydratePersonVideoTurns(ctx context.Context, dbc *db.DatabaseConnection, videos []templates.PersonVideo) error {
	ids := make([]pgtype.UUID, 0, len(videos))
	indices := make(map[string]int, len(videos))
	for i, video := range videos {
		needsTurns := false
		for _, evidence := range video.Speakers {
			if evidence.Kind != "Face" {
				needsTurns = true
				break
			}
		}
		if !needsTurns {
			continue
		}
		parsed, err := uuid.Parse(video.ID)
		if err != nil {
			continue
		}
		ids = append(ids, pgtype.UUID{Bytes: parsed, Valid: true})
		indices[video.ID] = i
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := sqlcQueries(dbc.Pool).PeopleHubHydratePersonVideoTurnsArgs(ctx, ids)
	if err != nil {
		return err
	}
	for _, sqlcRow := range rows {
		var id string
		var raw []byte
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&id, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&raw, sqlcRow.Turns); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
		index, ok := indices[id]
		if !ok {
			continue
		}
		starts := personTurnTimes(raw)
		durations := personTurnDurations(raw)
		for i := range videos[index].Speakers {
			evidence := &videos[index].Speakers[i]
			if evidence.Kind == "Face" {
				continue
			}
			evidence.Starts = starts[evidence.Speaker]
			evidence.Start = -1
			if len(evidence.Starts) > 0 {
				evidence.Start = evidence.Starts[0]
			}
			evidence.TalkSeconds = durations[evidence.Speaker]
		}
	}
	return err
}
func personTurnDurations(raw []byte) map[string]float64 {
	var turns []struct {
		Speaker    string `json:"speaker"`
		Start, End *float64
	}
	out := map[string]float64{}
	if json.Unmarshal(raw, &turns) != nil {
		return out
	}
	for _, turn := range turns {
		if turn.Start != nil && turn.End != nil && *turn.Start >= 0 && *turn.End > *turn.Start {
			out[turn.Speaker] += *turn.End - *turn.Start
		}
	}
	return out
}
func personTurnStarts(raw []byte) map[string]float64 {
	all := personTurnTimes(raw)
	starts := make(map[string]float64, len(all))
	for speaker, times := range all {
		if len(times) > 0 {
			starts[speaker] = times[0]
		}
	}
	return starts
}
func personTurnTimes(raw []byte) map[string][]float64 {
	var turns []struct {
		Speaker string   `json:"speaker"`
		Start   *float64 `json:"start"`
	}
	starts := map[string][]float64{}
	if json.Unmarshal(raw, &turns) != nil {
		return starts
	}
	for _, turn := range turns {
		if turn.Start == nil || *turn.Start < 0 {
			continue
		}
		starts[turn.Speaker] = append(starts[turn.Speaker], *turn.Start)
	}
	for speaker := range starts {
		sort.Float64s(starts[speaker])
		starts[speaker] = uniqueSortedTimes(starts[speaker])
	}
	return starts
}

func uniqueSortedTimes(times []float64) []float64 {
	if len(times) < 2 {
		return times
	}
	out := times[:1]
	for _, value := range times[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}
func firstPersonTurn(raw []byte, speaker string) float64 {
	if start, ok := personTurnStarts(raw)[speaker]; ok {
		return start
	}
	return -1
}
