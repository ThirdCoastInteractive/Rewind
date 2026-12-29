package content

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
)

// HandlePersonMergePreview validates and previews a person-ID merge without writing.
func HandlePersonMergePreview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handlePersonMerge(sm, dbc, true)
}

// HandlePersonMergeApply applies the merge after the user has reviewed its preview.
func HandlePersonMergeApply(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handlePersonMerge(sm, dbc, false)
}

// HandlePersonMergeOptions searches active people for the merge target picker.
func HandlePersonMergeOptions(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := appearanceActor(c, sm, false); err != nil {
			return err
		}
		var signals struct {
			Search string `json:"mergeSearch"`
			Target string `json:"mergeTarget"`
		}
		if err := datastar.ReadSignals(c.Request(), &signals); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid search")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		rows, err := listPeopleDirectoryPage(c.Request().Context(), dbc, strings.TrimSpace(signals.Search), pgtype.UUID{}, peopleTenant(c), 0, peopleVideoReadAccess(c))
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not search people")
		}
		if targetID, parseErr := uuid.Parse(strings.TrimSpace(signals.Target)); parseErr == nil && targetID.String() != id.String() {
			found := false
			for _, option := range rows {
				if option.ID == targetID.String() {
					found = true
					break
				}
			}
			if !found {
				selected, lookupErr := listPeopleDirectoryPageFilter(c.Request().Context(), dbc, "", pgtype.UUID{Bytes: targetID, Valid: true}, peopleTenant(c), 0, "", peopleVideoReadAccess(c))
				if lookupErr != nil {
					return echo.NewHTTPError(http.StatusInternalServerError, "could not load selected merge target")
				}
				rows = append(rows, selected...)
			}
		}
		rows, limited := limitPeopleMergeOptions(rows, strings.TrimSpace(signals.Target))
		view := templates.PersonHub{Person: templates.PersonDirectory{ID: id.String()}, MergeSearch: strings.TrimSpace(signals.Search), MergeTarget: strings.TrimSpace(signals.Target), MergeOptions: rows, MergeOptionsLimited: limited}
		view.PossibleMatches, err = loadSimilarPersonCandidates(c.Request().Context(), dbc, id, peopleTenant(c), peopleVideoReadAccess(c))
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not load possible matches")
		}
		common.SetSSEHeaders(c)
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonMergeOptions(view), datastar.WithSelectorID("person-merge-options"))
	}
}

func handlePersonMerge(sm *auth.SessionManager, dbc *db.DatabaseConnection, dryRun bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := appearanceActor(c, sm, true); err != nil {
			return err
		}
		from, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		targetRaw := strings.TrimSpace(c.FormValue("target_id"))
		mergeSearch := strings.TrimSpace(c.FormValue("merge_search"))
		target, parseErr := uuid.Parse(targetRaw)
		if parseErr != nil {
			return renderMergeNotice(c, dbc, from.String(), targetRaw, mergeSearch, "Choose a person to keep.", "")
		}
		if err := authorizeBatchMergePeople(c, dbc, common.ActorFrom(c), []string{from.String()}, target.String()); err != nil {
			return renderMergeNotice(c, dbc, from.String(), target.String(), mergeSearch, "These people or their evidence are not available in this library.", "")
		}
		store := people.NewStore(dbc)
		keeper, err := store.Get(c.Request().Context(), target.String())
		if err != nil {
			return renderMergeNotice(c, dbc, from.String(), target.String(), mergeSearch, "The person to keep could not be loaded.", "")
		}
		result, err := store.MergePeople(c.Request().Context(), from.String(), target.String(), dryRun)
		if err != nil {
			return renderMergeNotice(c, dbc, from.String(), target.String(), mergeSearch, "Could not merge these people. Check both records and try again.", "")
		}
		if !dryRun {
			view := templates.PersonHub{Person: templates.PersonDirectory{ID: from.String()}, MergeNotice: "Merge complete. The previous person link now opens the retained person."}
			view.MergeResult = &templates.PersonMergeSummary{TargetID: keeper.ID, TargetName: keeper.Name}
			return patchPersonMerge(c, view)
		}
		options, _ := listPeopleDirectoryPage(c.Request().Context(), dbc, mergeSearch, pgtype.UUID{}, peopleTenant(c), 0)
		view := templates.PersonHub{Person: templates.PersonDirectory{ID: from.String()}, MergeTarget: target.String(), MergeSearch: mergeSearch, MergeOptions: options}
		view.MergeResult = &templates.PersonMergeSummary{
			TargetID: keeper.ID, TargetName: keeper.Name, DryRun: true,
			Aliases: result.AliasCount, Shows: result.ShowCount, Identities: result.IdentityCount,
			FaceAssignments: result.FaceAssignmentCount, VoiceReferences: result.ReferenceCount,
			WikiPages: result.ArchivedWikiPages, ProfileConflicts: result.ProfileConflicts,
			ReferenceConflicts: result.ReferenceConflicts, MatchConflicts: result.MatchConflicts,
			ProposalConflicts: result.ProposalConflicts, CampaignConflicts: result.CampaignConflicts,
		}
		return patchPersonMerge(c, view)
	}
}

func renderMergeNotice(c echo.Context, dbc *db.DatabaseConnection, personID, targetID, search, message, notice string) error {
	options, _ := listPeopleDirectoryPage(c.Request().Context(), dbc, search, pgtype.UUID{}, peopleTenant(c), 0)
	view := templates.PersonHub{Person: templates.PersonDirectory{ID: personID}, MergeTarget: targetID, MergeSearch: search, MergeOptions: options, MergeError: message, MergeNotice: notice}
	return patchPersonMerge(c, view)
}

func patchPersonMerge(c echo.Context, view templates.PersonHub) error {
	common.SetSSEHeaders(c)
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonMergePanel(view), datastar.WithSelectorID("person-merge"))
}
