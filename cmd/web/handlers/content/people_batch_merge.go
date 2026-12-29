package content

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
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
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandlePeopleBatchMergePreview previews an explicitly selected set of source people.
func HandlePeopleBatchMergePreview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handlePeopleBatchMerge(sm, dbc, true)
}

// HandlePeopleBatchMergeApply atomically merges sources into the selected keeper.
func HandlePeopleBatchMergeApply(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handlePeopleBatchMerge(sm, dbc, false)
}

func handlePeopleBatchMerge(sm *auth.SessionManager, dbc *db.DatabaseConnection, dryRun bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, _, err := appearanceActor(c, sm, true)
		if err != nil {
			return err
		}
		actor := common.ActorFrom(c)
		if err := c.Request().ParseForm(); err != nil {
			return batchMergeErrorPatch(c, dbc, "Choose people and try again.")
		}
		keeperID := strings.TrimSpace(c.Request().PostForm.Get("keeper_id"))
		sources := c.Request().PostForm["source_ids"]
		if dryRun && len(c.Request().PostForm["participant_roles"]) > 0 {
			var roleErr error
			sources, keeperID, roleErr = parseBatchMergeRoles(c.Request().PostForm["participant_roles"])
			if roleErr != nil {
				return batchMergeErrorPatch(c, dbc, "Choose at least one source and exactly one keeper.")
			}
		}
		if len(sources) == 0 || len(sources)+1 > people.MaxBatchMergePeople {
			return batchMergeErrorPatch(c, dbc, "Select at least one source and keep the total at 100 people or fewer.")
		}
		for i := range sources {
			id, parseErr := uuid.Parse(strings.TrimSpace(sources[i]))
			if parseErr != nil {
				return batchMergeErrorPatch(c, dbc, "Choose people and try again.")
			}
			sources[i] = id.String()
		}
		keeperUUID, parseErr := uuid.Parse(keeperID)
		if parseErr != nil {
			return batchMergeErrorPatch(c, dbc, "Choose one keeper and try again.")
		}
		keeperID = keeperUUID.String()
		if err := authorizeBatchMergePeople(c, dbc, actor, sources, keeperID); err != nil {
			return batchMergeErrorPatch(c, dbc, "Some selected people or their evidence are not available in this library.")
		}
		store := people.NewStore(dbc)
		tenantID := ""
		if actor != nil {
			tenantID = actor.TenantID
		}
		var expected []people.MergePersonSnapshot
		if !dryRun {
			expected, err = parseBatchMergeSnapshots(c.Request().PostForm["participant_versions"])
			if err != nil {
				return batchMergeErrorPatch(c, dbc, "The preview details are missing. Preview the merge again.")
			}
		}
		result, err := store.MergePeopleBatchConfirm(c.Request().Context(), sources, keeperID, dryRun, tenantID, expected)
		if err != nil {
			slog.Warn("people batch merge rejected", "error", err)
			if errors.Is(err, people.ErrPersonMergeChanged) {
				view, loadErr := loadBatchMergeView(c, dbc, sources, keeperID)
				if loadErr == nil {
					view.Error = "A selected person changed since preview. Review the updated records and preview again."
					return batchMergePatch(c, view)
				}
			}
			return batchMergeErrorPatch(c, dbc, "The selected records changed or could not be merged. Review the people and preview again.")
		}
		if !dryRun {
			common.SetSSEHeaders(c)
			return datastar.NewSSE(c.Response().Writer, c.Request()).Redirect("/people")
		}
		view, err := loadBatchMergeView(c, dbc, sources, keeperID)
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not reload people")
		}
		keeper, ok := findDirectoryPerson(view.People, keeperID)
		if !ok {
			return batchMergeErrorPatch(c, dbc, "The keeper is no longer available. Preview again.")
		}
		summary := &templates.PersonBatchMergeSummary{
			KeeperID: keeperID, KeeperName: directoryPersonLabel(keeper), SourceIDs: append([]string(nil), sources...), DryRun: true,
			Aliases: result.AliasCount, Shows: result.ShowCount, Identities: result.IdentityCount,
			FaceAssignments: result.FaceAssignmentCount, VoiceReferences: result.ReferenceCount, WikiPages: result.ArchivedWikiPages, AffectedVideos: result.AffectedVideos,
			ProfileConflicts: result.ProfileConflicts, ReferenceConflicts: result.ReferenceConflicts, MatchConflicts: result.MatchConflicts,
			ProposalConflicts: result.ProposalConflicts, CampaignConflicts: result.CampaignConflicts,
		}
		for _, snapshot := range result.Snapshots {
			summary.Snapshots = append(summary.Snapshots, templates.PersonBatchMergeSnapshot{ID: snapshot.ID, Name: snapshot.Name, Revision: snapshot.Revision})
		}
		for _, id := range sources {
			if p, ok := findDirectoryPerson(view.People, id); ok {
				summary.SourceNames = append(summary.SourceNames, directoryPersonLabel(p))
			}
		}
		view.Summary = summary
		return batchMergePatch(c, view)
	}
}

func parseBatchMergeRoles(values []string) ([]string, string, error) {
	var sources []string
	keeper := ""
	seen := map[string]bool{}
	for _, value := range values {
		if value == "skip" {
			continue
		}
		parts := strings.Split(value, ":")
		if len(parts) != 2 || (parts[1] != "source" && parts[1] != "keeper") {
			return nil, "", errors.New("invalid participant role")
		}
		id, err := uuid.Parse(parts[0])
		if err != nil || seen[id.String()] {
			return nil, "", errors.New("duplicate or invalid participant")
		}
		seen[id.String()] = true
		if parts[1] == "keeper" {
			if keeper != "" {
				return nil, "", errors.New("multiple keepers")
			}
			keeper = id.String()
		} else {
			sources = append(sources, id.String())
		}
	}
	if keeper == "" || len(sources) == 0 || len(sources)+1 > people.MaxBatchMergePeople {
		return nil, "", errors.New("invalid participant selection")
	}
	return sources, keeper, nil
}

func parseBatchMergeSnapshots(values []string) ([]people.MergePersonSnapshot, error) {
	if len(values) == 0 || len(values) > people.MaxBatchMergePeople {
		return nil, errors.New("missing merge snapshots")
	}
	out := make([]people.MergePersonSnapshot, 0, len(values))
	for _, value := range values {
		parts := strings.SplitN(value, ":", 3)
		if len(parts) != 3 {
			return nil, errors.New("invalid merge snapshot")
		}
		id, err := uuid.Parse(parts[0])
		if err != nil {
			return nil, err
		}
		revision, err := strconv.ParseInt(parts[1], 10, 32)
		if err != nil || revision < 1 {
			return nil, errors.New("invalid merge revision")
		}
		name, err := base64.RawURLEncoding.DecodeString(parts[2])
		if err != nil {
			return nil, err
		}
		out = append(out, people.MergePersonSnapshot{ID: id.String(), Name: string(name), Revision: int32(revision)})
	}
	return out, nil
}

func authorizeBatchMergePeople(c echo.Context, dbc *db.DatabaseConnection, actor *plugin.Actor, sources []string, keeper string) error {
	if common.DenyUnscopedLibrary(c) {
		return errors.New("a workspace-scoped actor is required")
	}
	if dbc == nil || dbc.Pool == nil {
		return errors.New("database unavailable")
	}
	ids := append(append([]string(nil), sources...), keeper)
	seen := map[string]bool{}
	for _, raw := range ids {
		id, err := uuid.Parse(raw)
		if err != nil || seen[id.String()] {
			return errors.New("invalid or repeated person")
		}
		seen[id.String()] = true
		var visible bool
		err = dbc.Pool.QueryRow(c.Request().Context(), `SELECT EXISTS(SELECT 1 FROM people p WHERE id=$1 AND NOT hidden AND merged_into IS NULL
          AND (btrim(name)<>'' OR representative_id IS NULL OR EXISTS(SELECT 1 FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id
          WHERE f.person_id=p.id AND f.eligible AND NOT f.dismissed AND s.active AND s.status='succeeded' AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2)))`, pgtype.UUID{Bytes: id, Valid: true}, peopleTenant(c)).Scan(&visible)
		if err != nil {
			return err
		}
		if !visible {
			return errors.New("person is outside this library")
		}
	}
	sourceUUIDs := make([]uuid.UUID, 0, len(ids))
	for _, raw := range ids {
		id, err := uuid.Parse(raw)
		if err != nil {
			return err
		}
		sourceUUIDs = append(sourceUUIDs, id)
	}
	rows, err := dbc.Pool.Query(c.Request().Context(), `
SELECT DISTINCT person_id,video_id FROM (
 SELECT person_id,video_id FROM video_speaker_identities WHERE person_id=ANY($1::uuid[])
 UNION SELECT f.person_id,s.video_id FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id WHERE f.person_id=ANY($1::uuid[])
 UNION SELECT person_id,video_id FROM face_corrections WHERE person_id=ANY($1::uuid[])
 UNION SELECT p.person_id,r.video_id FROM voice_profile_references r JOIN voice_profiles p ON p.id=r.profile_id WHERE p.person_id=ANY($1::uuid[])
 UNION SELECT p.person_id,m.video_id FROM voice_auto_matches m JOIN voice_profiles p ON p.id=m.profile_id WHERE p.person_id=ANY($1::uuid[])
 UNION SELECT person_id,video_id FROM speaker_match_proposals WHERE person_id=ANY($1::uuid[])
 UNION SELECT person_id,video_id FROM speaker_match_rejections WHERE person_id=ANY($1::uuid[])
) evidence ORDER BY person_id,video_id`, sourceUUIDs)
	if err != nil {
		return err
	}
	defer rows.Close()
	evidencePeople := map[string]bool{}
	for rows.Next() {
		var personID pgtype.UUID
		var videoID pgtype.UUID
		if err := rows.Scan(&personID, &videoID); err != nil {
			return err
		}
		evidencePeople[personID.String()] = true
		video, err := common.RequireVideoPreviewMetadata(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite)
		if err != nil || video == nil {
			return errors.New("evidence is outside this library")
		}
		if guards := plugin.Guards(); guards != nil && !guards.Allow(c.Request().Context(), actor, plugin.ActionVideoWrite, uuidText(videoID)) {
			return errors.New("evidence is not writable")
		}
	}
	if plugin.Guards() != nil {
		for _, id := range ids {
			if !evidencePeople[id] {
				return errors.New("workspace-scoped people must have evidence in this library")
			}
		}
	}
	return rows.Err()
}

func loadBatchMergeView(c echo.Context, dbc *db.DatabaseConnection, ids []string, keeper string) (templates.PersonBatchMergeView, error) {
	view := templates.PersonBatchMergeView{SelectedIDs: append([]string(nil), ids...), KeeperID: keeper}
	seen := map[string]bool{}
	for _, raw := range append(append([]string(nil), ids...), keeper) {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			return view, err
		}
		id := parsed.String()
		if seen[id] {
			continue
		}
		seen[id] = true
		rows, err := listPeopleDirectoryPageFilter(c.Request().Context(), dbc, "", pgtype.UUID{Bytes: parsed, Valid: true}, peopleTenant(c), 0, "")
		if err != nil {
			return view, err
		}
		if len(rows) == 1 {
			view.People = append(view.People, rows[0])
		}
	}
	return view, nil
}

func findDirectoryPerson(rows []templates.PersonDirectory, id string) (templates.PersonDirectory, bool) {
	for _, row := range rows {
		if row.ID == id {
			return row, true
		}
	}
	return templates.PersonDirectory{}, false
}

func directoryPersonLabel(p templates.PersonDirectory) string {
	if strings.TrimSpace(p.Name) == "" {
		return "Unnamed person"
	}
	return p.Name
}

func batchMergePatch(c echo.Context, view templates.PersonBatchMergeView) error {
	common.SetSSEHeaders(c)
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonBatchMergePanel(view), datastar.WithSelectorID("people-batch-merge"))
}

func batchMergeErrorPatch(c echo.Context, dbc *db.DatabaseConnection, message string) error {
	view := templates.PersonBatchMergeView{Error: message}
	if dbc != nil {
		if rows, err := listPeopleDirectoryPage(c.Request().Context(), dbc, "", pgtype.UUID{}, peopleTenant(c), 0); err == nil {
			if len(rows) > 100 {
				rows = rows[:100]
			}
			view.People = rows
		}
	}
	return batchMergePatch(c, view)
}
