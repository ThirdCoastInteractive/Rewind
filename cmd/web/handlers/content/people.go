package content

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

const maxPersonNameRunes = 80

func personPortraitURL(id string, available bool) string {
	if !available || id == "" {
		return ""
	}
	return "/api/people/" + id + "/representative"
}

func peopleVideoReadAccess(c echo.Context) func(string) bool {
	guards := plugin.Guards()
	if guards == nil {
		return nil
	}
	actor := common.ActorFrom(c)
	ctx := c.Request().Context()
	cache := map[string]bool{}
	return func(videoID string) bool {
		if allowed, ok := cache[videoID]; ok {
			return allowed
		}
		allowed := guards.Allow(ctx, actor, plugin.ActionVideoRead, videoID)
		cache[videoID] = allowed
		return allowed
	}
}

// HandlePeoplePage serves GET /people.
func HandlePeoplePage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := appearanceActor(c, sm, false)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		query := strings.TrimSpace(c.QueryParam("q"))
		filter := normalizePeopleFilter(c.QueryParam("filter"))
		page := peoplePageNumber(c.QueryParam("page"))
		rows, err := listPeopleDirectoryPageFilter(c.Request().Context(), dbc, query, pgtype.UUID{}, peopleTenant(c), (page-1)*100, filter, peopleVideoReadAccess(c))
		if err != nil {
			slog.Error("failed to list people", "error", err)
			return echo.NewHTTPError(http.StatusInternalServerError, "could not load people")
		}
		more := len(rows) > 100
		if more {
			rows = rows[:100]
		}
		var faceFilterID pgtype.UUID
		if rawID := strings.TrimSpace(c.QueryParam("face_person")); rawID != "" {
			parsed, parseErr := uuid.Parse(rawID)
			if parseErr != nil {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid face person")
			}
			faceFilterID = pgtype.UUID{Bytes: parsed, Valid: true}
		}
		view := templates.PeopleHub{People: rows, FaceFilterPersonID: rawFacePersonID(faceFilterID), FacePage: peoplePageNumber(c.QueryParam("faces_page")), Search: query, Page: page, More: more, Filter: filter}
		view.BatchMerge.People = rows
		notice := ""
		if c.QueryParam("name_error") == "1" {
			notice = "Enter a valid name of 80 characters or fewer."
		}
		return templates.PeopleHubPage(view, notice, username).Render(c.Request().Context(), c.Response())
	}
}

// HandlePeopleFinderSection loads the appearance finder after the directory is visible.
func HandlePeopleFinderSection(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := appearanceActor(c, sm, false)
		if err != nil {
			return err
		}
		returnURL := appearanceReturnURL(c.QueryParam("return_url"), "")
		view, err := loadAppearanceFinder(c, dbc, user, "", "", returnURL)
		if err != nil {
			slog.Error("failed to load people appearance finder", "error", err)
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PeopleFinderError("Could not load appearance tools.", returnURL), datastar.WithSelectorID("people-finder-section"))
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PeopleFinderFragment(view), datastar.WithSelectorID("people-finder-section"))
	}
}

// HandlePeopleFaceReviewSection loads face review after the directory is visible.
func HandlePeopleFaceReviewSection(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := appearanceActor(c, sm, false); err != nil {
			return err
		}
		tenant := peopleTenant(c)
		facePage := peoplePageNumber(c.QueryParam("faces_page"))
		page := facePage - 1
		var personID pgtype.UUID
		personName := ""
		if rawID := strings.TrimSpace(c.QueryParam("face_person")); rawID != "" {
			parsed, err := uuid.Parse(rawID)
			if err != nil {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid face person")
			}
			personID = pgtype.UUID{Bytes: parsed, Valid: true}
			err = dbc.Pool.QueryRow(c.Request().Context(), `SELECT name FROM people WHERE id=$1 AND merged_into IS NULL`, personID).Scan(&personName)
			if errors.Is(err, pgx.ErrNoRows) || strings.TrimSpace(personName) == "" {
				return echo.NewHTTPError(http.StatusNotFound, "person not found")
			}
			if err != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, "could not load face review")
			}
		}
		facePeople, limited, err := listFacePickerPeople(c.Request().Context(), dbc, "")
		if err != nil {
			slog.Error("failed to list people for face review", "error", err)
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PeopleFaceReviewError(rawFacePersonID(personID), facePage), datastar.WithSelectorID("people-face-review-section"))
		}
		faces, more, err := listUnassignedFaceReview(c, dbc, tenant, personID, page)
		if err != nil {
			slog.Error("failed to list unassigned face observations", "error", err)
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PeopleFaceReviewError(rawFacePersonID(personID), facePage), datastar.WithSelectorID("people-face-review-section"))
		}
		view := templates.PeopleHub{FacePeople: facePeople, FacePeopleLimited: limited, FaceFilterPersonID: rawFacePersonID(personID), FaceFilterPersonName: personName, UnassignedFaces: faces, MoreUnassignedFaces: more, FacePage: page + 1}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PeopleFaceReviewFragment(view), datastar.WithSelectorID("people-face-review-section"))
	}
}

const facePickerLimit = 100

// listFacePickerPeople returns named people for the face assignment picker.
// It reads names only. The directory query also loads voice and appearance
// evidence, which made every keystroke in this picker take about a second.
func listFacePickerPeople(ctx context.Context, dbc *db.DatabaseConnection, query string) ([]templates.PersonDirectory, bool, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, false, errors.New("database unavailable")
	}
	rows, err := sqlcQueries(dbc.Pool).PeopleListFacePickerPeopleArgs(ctx, strings.TrimSpace(query), facePickerLimit+1)
	if err != nil {
		return nil, false, err
	}
	var out []templates.PersonDirectory
	for _, sqlcRow := range rows {
		var person templates.PersonDirectory
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&person.ID, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&person.Name, sqlcRow.Name); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, false, err
		}
		out = append(out, person)
	}
	if err != nil {
		return nil, false, err
	}
	limited := len(out) > facePickerLimit
	if limited {
		out = out[:facePickerLimit]
	}
	return out, limited, nil
}

type faceReviewCandidate struct {
	id, video, setID pgtype.UUID
	title            string
	at, score        float64
	frameRef         string
	fingerprint      string
	sampleIndex      int32
	faceIndex        int32
	preview          bool
}

type faceReviewAccess struct {
	read, write bool
}

func filterUnassignedFaceReview(candidates []faceReviewCandidate, accessFor func(pgtype.UUID) (faceReviewAccess, error)) ([]templates.UnassignedFaceReview, bool, error) {
	out := make([]templates.UnassignedFaceReview, 0, 24)
	more := len(candidates) > 24
	if len(candidates) > 24 {
		candidates = candidates[:24]
	}
	access := map[string]faceReviewAccess{}
	checked := map[string]bool{}
	for i := range candidates {
		videoID := uuidText(candidates[i].video)
		if !checked[videoID] {
			allowed, err := accessFor(candidates[i].video)
			if err != nil {
				return nil, false, err
			}
			checked[videoID], access[videoID] = true, allowed
		}
		x := candidates[i]
		if !access[videoID].read {
			continue
		}
		id := uuidText(x.id)
		_, cached := frames.Default.CachedReference(x.frameRef)
		out = append(out, templates.UnassignedFaceReview{ID: id, VideoID: videoID, VideoTitle: x.title, Timestamp: x.at, Score: x.score, PreviewURL: "/api/faces/" + id + "/preview", PreviewAvailable: cached || x.preview, CanAssign: access[videoID].write})
		if len(out) == 24 {
			break
		}
	}
	return out, more, nil
}

func rawFacePersonID(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuidText(id)
}

func listUnassignedFaceReview(c echo.Context, dbc *db.DatabaseConnection, tenant, personID pgtype.UUID, page int) ([]templates.UnassignedFaceReview, bool, error) {
	ctx := c.Request().Context()
	rows, err := sqlcQueries(dbc.Pool).PeopleListUnassignedFaceReviewArgs(ctx, tenant, max(0, page)*24, personID)
	if err != nil {
		return nil, false, err
	}
	var candidates []faceReviewCandidate
	for _, sqlcRow := range rows {
		var x faceReviewCandidate
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&x.id, sqlcRow.ID); err != nil {
				return err
			}
			if err := sqlcAssign(&x.video, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&x.title, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&x.at, sqlcRow.SampleTs); err != nil {
				return err
			}
			if err := sqlcAssign(&x.score, sqlcRow.Score); err != nil {
				return err
			}
			if err := sqlcAssign(&x.frameRef, sqlcRow.FrameRef); err != nil {
				return err
			}
			if err := sqlcAssign(&x.setID, sqlcRow.ID_2); err != nil {
				return err
			}
			if err := sqlcAssign(&x.fingerprint, sqlcRow.AssetFingerprint); err != nil {
				return err
			}
			if err := sqlcAssign(&x.sampleIndex, sqlcRow.SampleIndex); err != nil {
				return err
			}
			if err := sqlcAssign(&x.faceIndex, sqlcRow.FaceIndex); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, false, err
		}
		candidates = append(candidates, x)
	}
	if err != nil {
		return nil, false, err
	}
	actor := common.ActorFrom(c)
	actorTenant := ""
	if actor != nil {
		actorTenant = actor.TenantID
	}
	return filterUnassignedFaceReview(candidates, func(videoID pgtype.UUID) (faceReviewAccess, error) {
		videoKey := uuidText(videoID)
		asset, allowed, lookupErr := faceReviewVideo(ctx, dbc, videoID, actorTenant)
		if lookupErr != nil {
			return faceReviewAccess{}, lookupErr
		}
		access := faceReviewAccess{read: allowed, write: allowed}
		if allowed {
			if guards := plugin.Guards(); guards != nil {
				access.read = guards.Allow(ctx, actor, plugin.ActionVideoRead, videoKey)
				access.write = access.read && guards.Allow(ctx, actor, plugin.ActionVideoWrite, videoKey)
			}
			for i := range candidates {
				if uuidText(candidates[i].video) != videoKey {
					continue
				}
				face := &candidates[i]
				if _, cached := frames.Default.CachedReference(face.frameRef); cached || frames.HasFacePreview(asset, face.fingerprint, uuidText(face.setID), face.sampleIndex, face.faceIndex) {
					face.preview = true
				}
			}
		}
		return access, nil
	})
}

// faceReviewVideo loads only the path and duration needed to find a stored crop.
func faceReviewVideo(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, actorTenant string) (frames.Asset, bool, error) {
	q := dbc.Queries(ctx)
	var meta *db.GetVideoPreviewMetadataRow
	var err error
	if actorTenant == "" {
		meta, err = q.GetVideoPreviewMetadata(ctx, videoID)
	} else {
		tenantID := db.ParseTenant(actorTenant)
		if !tenantID.Valid {
			return frames.Asset{}, false, errors.New("invalid tenant")
		}
		row, rowErr := q.GetVideoPreviewMetadataByTenant(ctx, &db.GetVideoPreviewMetadataByTenantParams{ID: videoID, TenantID: tenantID})
		err = rowErr
		if rowErr == nil && row != nil {
			meta = &db.GetVideoPreviewMetadataRow{ID: row.ID, VideoPath: row.VideoPath, DurationSeconds: row.DurationSeconds}
		}
	}
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && meta == nil) {
		return frames.Asset{}, false, nil
	}
	if err != nil {
		return frames.Asset{}, false, err
	}
	path := ""
	if meta.VideoPath != nil {
		path = *meta.VideoPath
	}
	duration := 0.0
	if meta.DurationSeconds != nil {
		duration = float64(*meta.DurationSeconds)
	}
	asset, resolveErr := frames.Resolve(uuidText(videoID), path, duration)
	if resolveErr != nil {
		return frames.Asset{}, true, nil
	}
	return asset, true, nil
}

func normalizePeopleFilter(filter string) string {
	switch filter {
	case "unlinked", "no_voiceprint", "pending", "hidden":
		return filter
	}
	return ""
}

// HandlePeopleGrid returns only the directory results for live search/filter changes.
func HandlePeopleGrid(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
		}
		var sig struct {
			Search string `json:"peopleSearch"`
			Filter string `json:"peopleFilter"`
		}
		if err := datastar.ReadSignals(c.Request(), &sig); err != nil {
			return echo.NewHTTPError(400, "invalid search")
		}
		page, err := listPeopleDirectoryPageFilter(c.Request().Context(), dbc, strings.TrimSpace(sig.Search), pgtype.UUID{}, peopleTenant(c), 0, normalizePeopleFilter(sig.Filter), peopleVideoReadAccess(c))
		if err != nil {
			return echo.NewHTTPError(500, "could not load people")
		}
		more := len(page) > 100
		if more {
			page = page[:100]
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
			templates.PeopleDirectoryGrid(templates.PeopleHub{People: page, Search: strings.TrimSpace(sig.Search), Filter: normalizePeopleFilter(sig.Filter), Page: 1, More: more}),
			datastar.WithSelectorID("people-grid"),
			datastar.WithModeReplace(),
		)
	}
}

// HandlePeopleDirectoryDetails loads portraits for the people already listed on this page.
func HandlePeopleDirectoryDetails(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
		}
		query := strings.TrimSpace(c.QueryParam("q"))
		filter := normalizePeopleFilter(c.QueryParam("filter"))
		page := peoplePageNumber(c.QueryParam("page"))
		action := templates.PeopleDirectoryDetailsAction(templates.PeopleHub{Search: query, Filter: filter, Page: page})
		fail := func() error {
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
				templates.PeopleDirectoryDetailsError(action),
				datastar.WithSelectorID("people-directory-details"),
				datastar.WithModeReplace(),
			)
		}
		rows, err := listPeopleDirectoryPageFilter(c.Request().Context(), dbc, query, pgtype.UUID{}, peopleTenant(c), (page-1)*100, filter, peopleVideoReadAccess(c))
		if err != nil {
			slog.Error("failed to load people directory details", "error", err)
			return fail()
		}
		more := len(rows) > 100
		if more {
			rows = rows[:100]
		}
		if err := applyPeopleDirectoryPortraits(c.Request().Context(), dbc, peopleTenant(c), rows); err != nil {
			slog.Error("failed to load people portraits", "error", err)
			return fail()
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
			templates.PeopleDirectoryGrid(templates.PeopleHub{People: rows, Search: query, Filter: filter, Page: page, More: more, DirectoryPortraits: true}),
			datastar.WithSelectorID("people-grid"),
			datastar.WithModeReplace(),
		)
	}
}

// HandlePeopleFaceOptions searches the current people directory for the face
// assignment picker. The face ID is validated because it selects a DOM target.
func HandlePeopleFaceOptions(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
		}
		faceID := c.QueryParam("face_id")
		if _, err := uuid.Parse(faceID); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid face id")
		}
		people, limited, err := listFacePickerPeople(c.Request().Context(), dbc, c.QueryParam("q"))
		if err != nil {
			slog.Error("failed to search people for face assignment", "error", err)
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FacePeoplePicker(faceID, nil, "Could not load people. Try again."), datastar.WithSelectorID("face-person-options-"+faceID))
		}
		if len(people) == 0 {
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FacePeoplePicker(faceID, nil, "No named people match."), datastar.WithSelectorID("face-person-options-"+faceID))
		}
		message := ""
		if limited {
			message = "Keep typing to narrow this list."
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.FacePeoplePicker(faceID, people, message), datastar.WithSelectorID("face-person-options-"+faceID))
	}
}

// HandlePeopleCreate serves POST /people. It names a person and does not
// attach them to a creator or guess which shows they host.
func HandlePeopleCreate(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		name, err := normalizePersonName(c.FormValue("name"))
		if err != nil {
			people, listErr := listPeopleDirectoryPage(c.Request().Context(), dbc, "", pgtype.UUID{}, peopleTenant(c), 0)
			if listErr != nil {
				return echo.NewHTTPError(http.StatusBadRequest, err.Error())
			}
			c.Response().WriteHeader(http.StatusBadRequest)
			return templates.PeoplePage(people, err.Error(), username).Render(c.Request().Context(), c.Response())
		}
		if dbc == nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not add person")
		}
		ctx := c.Request().Context()
		store := people.NewStore(dbc)
		roster, err := store.List(ctx, people.ListFilter{})
		if err != nil {
			slog.Error("failed to list people for create", "error", err)
			return echo.NewHTTPError(http.StatusInternalServerError, "could not add person")
		}
		pages, err := store.CreatorPages(ctx)
		if err != nil {
			slog.Error("failed to list creator pages for create", "error", err)
			return echo.NewHTTPError(http.StatusInternalServerError, "could not add person")
		}
		plan, err := people.PlanCreate(ctx, name, nil, roster, pages)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		if !plan.Write {
			directory, listErr := listPeopleDirectoryPage(ctx, dbc, "", pgtype.UUID{}, peopleTenant(c), 0)
			if listErr != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, "could not add person")
			}
			return templates.PeoplePage(directory, peopleCreateNotice(plan), username).Render(ctx, c.Response())
		}
		created, err := store.ApplyCreate(ctx, plan, false)
		if err != nil || created.ID == "" {
			slog.Error("failed to create person", "error", err)
			return echo.NewHTTPError(http.StatusInternalServerError, "could not add person")
		}
		return c.Redirect(http.StatusFound, "/people/"+created.ID)
	}
}

func peopleCreateNotice(plan people.CreatePlan) string {
	switch plan.Status {
	case "duplicate":
		name := plan.Name
		if plan.Person != nil && plan.Person.Name != "" {
			name = plan.Person.Name
		}
		return name + " already exists. Nothing was saved."
	case "ambiguous":
		names := people.CandidateNames(plan.Candidates)
		if len(names) == 0 {
			return "More than one match. Nothing was saved."
		}
		return "More than one match: " + strings.Join(names, ", ") + ". Nothing was saved."
	default:
		return "Nothing was saved."
	}
}

func normalizePersonName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("enter a name")
	}
	if utf8.RuneCountInString(name) > maxPersonNameRunes {
		return "", errors.New("name is too long")
	}
	return name, nil
}

type personDirectoryScan struct {
	ID                                                   string
	Name                                                 string
	Hidden                                               bool
	Aliases                                              []string
	WikiSlug                                             string
	CreatorID                                            string
	CreatorName                                          string
	ShowID                                               string
	ShowName                                             string
	Role                                                 string
	HasVoice, VoiceEnabled                               bool
	Usable, Pending, Stale, Appearances, Manual, Matched int64
	ReviewCount                                          int64
	AppearanceVideoIDs                                   []string
	PortraitAvailable                                    bool
}

func groupPeopleDirectory(rows []personDirectoryScan) []templates.PersonDirectory {
	var out []templates.PersonDirectory
	index := map[string]int{}
	for _, row := range rows {
		i, ok := index[row.ID]
		if !ok {
			out = append(out, templates.PersonDirectory{
				ID:                 row.ID,
				Name:               row.Name,
				PortraitURL:        personPortraitURL(row.ID, row.PortraitAvailable),
				Hidden:             row.Hidden,
				AppearanceVideoIDs: append([]string(nil), row.AppearanceVideoIDs...),
				PortraitAvailable:  row.PortraitAvailable,
				Aliases:            append([]string(nil), row.Aliases...),
				WikiSlug:           row.WikiSlug,
				CreatorID:          row.CreatorID,
				CreatorName:        row.CreatorName,
				HasVoice:           row.HasVoice, VoiceEnabled: row.VoiceEnabled, Usable: row.Usable, Pending: row.Pending, Stale: row.Stale, Appearances: row.Appearances, Manual: row.Manual, Matched: row.Matched, ReviewCount: row.ReviewCount,
			})
			i = len(out) - 1
			index[row.ID] = i
		}
		if row.ShowID == "" {
			continue
		}
		out[i].Shows = append(out[i].Shows, templates.PersonShow{
			CreatorID: row.ShowID,
			Name:      row.ShowName,
			Role:      row.Role,
		})
	}
	return out
}

func sortPeopleDirectory(rows []templates.PersonDirectory) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		aNamed, bNamed := strings.TrimSpace(a.Name) != "", strings.TrimSpace(b.Name) != ""
		if aNamed != bNamed {
			return aNamed
		}
		if a.Appearances != b.Appearances {
			return a.Appearances > b.Appearances
		}
		if strings.ToLower(a.Name) != strings.ToLower(b.Name) {
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		}
		return a.ID < b.ID
	})
}

func listPeopleDirectory(ctx context.Context, dbc *db.DatabaseConnection) ([]templates.PersonDirectory, error) {
	return listPeopleDirectoryPage(ctx, dbc, "", pgtype.UUID{}, pgtype.UUID{Valid: true}, 0)
}

func listPeopleDirectoryPage(ctx context.Context, dbc *db.DatabaseConnection, query string, id, tenant pgtype.UUID, offset int, access ...func(string) bool) ([]templates.PersonDirectory, error) {
	return listPeopleDirectoryPageFilter(ctx, dbc, query, id, tenant, offset, "", access...)
}

func listPeopleDirectoryAll(ctx context.Context, dbc *db.DatabaseConnection, query string, id, tenant pgtype.UUID, filter string, access ...func(string) bool) ([]templates.PersonDirectory, error) {
	return listPeopleDirectoryPageFilter(ctx, dbc, query, id, tenant, -1, filter, access...)
}

func listPeopleDirectoryPageFilter(ctx context.Context, dbc *db.DatabaseConnection, query string, id, tenant pgtype.UUID, offset int, filter string, access ...func(string) bool) ([]templates.PersonDirectory, error) {
	if !id.Valid && offset >= 0 && peopleDirectoryUsesSummary(access) {
		return listPeopleDirectorySummary(ctx, dbc, query, tenant, offset, filter)
	}
	return listPeopleDirectoryFull(ctx, dbc, query, id, tenant, offset, filter, access...)
}

// peopleDirectoryUsesSummary reports whether appearance counts can be taken from SQL.
// Local authorization allows every video the directory query already scoped to the tenant.
// A custom video-read rule still uses the full directory so the recounted order stays exact.
func peopleDirectoryUsesSummary(access []func(string) bool) bool {
	if len(access) > 0 && access[0] != nil && !builtin.OSSGuards() {
		return false
	}
	return true
}

func listPeopleDirectorySummary(ctx context.Context, dbc *db.DatabaseConnection, query string, tenant pgtype.UUID, offset int, filter string) ([]templates.PersonDirectory, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if offset < 0 {
		offset = 0
	}
	if offset > 100000 {
		offset = 100000
	}
	tx, err := dbc.Pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// sqlc-ok: session setting for this read; the directory plan was measured with JIT off.
	if _, err = tx.Exec(ctx, "SET LOCAL jit=off"); err != nil {
		return nil, err
	}
	rows, err := db.New(tx).PeopleDirectoryPage(ctx, &db.PeopleDirectoryPageParams{
		PageOffset:      int32(offset),
		PageLimit:       101,
		TenantID:        tenant,
		DirectoryFilter: filter,
		Query:           query,
	})
	if err != nil {
		return nil, err
	}
	people := make([]templates.PersonDirectory, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		people = append(people, templates.PersonDirectory{
			ID:          uuidText(row.ID),
			Name:        row.Name,
			Hidden:      row.Hidden,
			Appearances: row.Appearances,
		})
	}
	return people, nil
}

func applyPeopleDirectoryPortraits(ctx context.Context, dbc *db.DatabaseConnection, tenant pgtype.UUID, people []templates.PersonDirectory) error {
	if len(people) == 0 || dbc == nil || dbc.Pool == nil {
		return nil
	}
	ids := make([]pgtype.UUID, 0, len(people))
	for _, person := range people {
		parsed, err := uuid.Parse(person.ID)
		if err != nil {
			continue
		}
		ids = append(ids, pgtype.UUID{Bytes: parsed, Valid: true})
		if len(ids) == 100 {
			break
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := db.New(dbc.Pool).PeopleDirectoryPortraits(ctx, &db.PeopleDirectoryPortraitsParams{TenantID: tenant, PersonIds: ids})
	if err != nil {
		return err
	}
	available := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row != nil && row.PortraitAvailable {
			available[uuidText(row.ID)] = true
		}
	}
	for i := range people {
		if !available[people[i].ID] {
			continue
		}
		people[i].PortraitAvailable = true
		people[i].PortraitURL = personPortraitURL(people[i].ID, true)
	}
	return nil
}

func listPeopleDirectoryFull(ctx context.Context, dbc *db.DatabaseConnection, query string, id, tenant pgtype.UUID, offset int, filter string, access ...func(string) bool) ([]templates.PersonDirectory, error) {
	if dbc == nil || dbc.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	// This interactive query is dominated by JIT compilation at directory scale.
	// Keep the setting local to this read transaction, never the shared pool.
	tx, err := dbc.Pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SET LOCAL jit=off"); err != nil {
		return nil, err
	}
	rows, err := db.New(tx).PeopleDirectory(ctx, &db.PeopleDirectoryParams{
		Column1:  query,
		Column2:  id,
		TenantID: tenant,
		Column4:  filter,
	})
	if err != nil {
		return nil, err
	}
	scanned := make([]personDirectoryScan, 0, len(rows))
	for _, item := range rows {
		if item == nil {
			continue
		}
		row := personDirectoryScan{
			ID:                 uuidText(item.ID),
			Name:               item.Name,
			Aliases:            append([]string(nil), item.PPublicAliases...),
			WikiSlug:           item.WikiSlug,
			CreatorID:          uuidText(item.CreatorID),
			ShowID:             uuidText(item.ShowCreatorID),
			HasVoice:           item.Exists,
			VoiceEnabled:       item.Column11,
			Usable:             item.Usable,
			Pending:            item.Pending,
			Stale:              item.Stale,
			Appearances:        item.Total,
			Manual:             item.Manual,
			Matched:            item.Matched,
			ReviewCount:        item.N,
			Hidden:             item.Hidden,
			AppearanceVideoIDs: append([]string(nil), item.Column20...),
			PortraitAvailable:  item.Exists_2,
		}
		if item.Name_2 != nil {
			row.CreatorName = *item.Name_2
		}
		if item.Name_3 != nil {
			row.ShowName = *item.Name_3
		}
		if item.Role != nil {
			row.Role = *item.Role
		}
		scanned = append(scanned, row)
	}
	people := groupPeopleDirectory(scanned)
	if len(access) > 0 && access[0] != nil {
		for i := range people {
			count := int64(0)
			for _, videoID := range people[i].AppearanceVideoIDs {
				if access[0](videoID) {
					count++
				}
			}
			people[i].Appearances = count
		}
	}
	sortPeopleDirectory(people)
	if offset >= 0 && offset > len(people) {
		return []templates.PersonDirectory{}, nil
	}
	if offset > 0 {
		people = people[offset:]
	}
	if offset >= 0 && len(people) > 101 {
		people = people[:101]
	}
	return people, nil
}

func uuidText(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}

func textValue(v pgtype.Text) string {
	if !v.Valid {
		return ""
	}
	return v.String
}
