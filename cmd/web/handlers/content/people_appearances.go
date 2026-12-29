package content

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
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
	"thirdcoast.systems/rewind/internal/voicecampaign"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

var peopleAppearanceOrigin = http.NewCrossOriginProtection()

func appearanceRequest(values url.Values) (voicecampaign.Request, error) {
	req := voicecampaign.Request{ShowID: strings.TrimSpace(values.Get("show_id")), PersonID: strings.TrimSpace(values.Get("person_id")), MaxVideos: 20}
	if _, err := uuid.Parse(req.ShowID); err != nil {
		return req, errors.New("choose a show")
	}
	if req.PersonID != "" {
		if _, err := uuid.Parse(req.PersonID); err != nil {
			return req, errors.New("invalid person")
		}
	}
	for _, key := range []string{"scan_existing", "auto_new"} {
		if value := values.Get(key); value != "" && value != "true" {
			return req, errors.New("invalid matching option")
		}
	}
	req.ScanExisting = values.Get("scan_existing") == "true"
	req.AutoNew = values.Get("auto_new") == "true"
	if !req.ScanExisting && !req.AutoNew {
		return req, errors.New("choose existing episodes, automatic new episodes, or both")
	}
	if value := values.Get("max_videos"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 100 {
			return req, errors.New("choose an existing batch size from 1 to 100")
		}
		req.MaxVideos = n
	}
	return req, nil
}

func appearanceReturnURL(raw, personID string) string {
	peopleURL := "/people"
	if personID != "" {
		if id, err := uuid.Parse(personID); err == nil {
			peopleURL += "/" + id.String()
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" || u.Fragment != "" {
		return peopleURL
	}
	if u.Path != "/people" {
		id := strings.TrimPrefix(u.Path, "/people/")
		if _, err := uuid.Parse(id); err != nil || !strings.HasPrefix(u.Path, "/people/") {
			return peopleURL
		}
	}
	return u.String()
}

func appearanceActor(c echo.Context, sm *auth.SessionManager, write bool) (pgtype.UUID, string, error) {
	user, name, err := common.RequireSessionUser(c, sm)
	if err != nil {
		return user, name, err
	}
	if common.DenyUnscopedLibrary(c) {
		return user, name, echo.NewHTTPError(http.StatusForbidden, "workspace is required")
	}
	actor := common.ActorFrom(c)
	if !builtin.OSSGuards() {
		tenant := ""
		if actor != nil {
			tenant = actor.TenantID
		}
		c.SetRequest(c.Request().WithContext(plugin.WithTenantScope(c.Request().Context(), tenant, true)))
	}
	if write {
		if err := peopleAppearanceOrigin.Check(c.Request()); err != nil {
			return user, name, echo.NewHTTPError(http.StatusForbidden, "cross-site matching request rejected")
		}
		if guards := plugin.Guards(); guards != nil && !guards.Allow(c.Request().Context(), actor, plugin.ActionVideoWrite, "") {
			return user, name, echo.NewHTTPError(http.StatusForbidden, "video edit access is required")
		}
	}
	return user, name, nil
}

func loadAppearanceFinder(c echo.Context, dbc *db.DatabaseConnection, user pgtype.UUID, personID, personName, returnURL string) (templates.AppearanceFinder, error) {
	if personID != "" && personName == "" {
		personName = "this person"
	}
	view := templates.AppearanceFinder{PersonID: personID, PersonName: personName, ReturnURL: appearanceReturnURL(returnURL, personID), MaxVideos: 20}
	if dbc == nil || dbc.Pool == nil {
		return view, errors.New("database unavailable")
	}
	var person pgtype.UUID
	if personID != "" {
		if err := person.Scan(personID); err != nil {
			return view, err
		}
	}
	rows, err := dbc.Pool.Query(c.Request().Context(), `SELECT c.id::text,c.name FROM creators c WHERE EXISTS(SELECT 1 FROM person_shows p JOIN people pe ON pe.id=p.person_id WHERE p.show_creator_id=c.id AND NOT pe.hidden AND pe.merged_into IS NULL AND ($1::uuid IS NULL OR p.person_id=$1)) ORDER BY lower(c.name),c.id LIMIT 100`, person)
	if err != nil {
		return view, err
	}
	for rows.Next() {
		var show templates.AppearanceShow
		if err = rows.Scan(&show.ID, &show.Name); err != nil {
			rows.Close()
			return view, err
		}
		view.Shows = append(view.Shows, show)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return view, err
	}
	if len(view.Shows) == 1 {
		view.SelectedShowID = view.Shows[0].ID
	}
	statuses, err := voicecampaign.New(dbc).List(c.Request().Context(), user, "")
	if err != nil {
		return view, err
	}
	for _, status := range statuses {
		if !appearanceCampaignApplies(status, personID, view.Shows) {
			continue
		}
		view.Campaigns = append(view.Campaigns, appearanceCampaignView(status))
		if len(view.Campaigns) >= 5 {
			break
		}
	}
	return view, nil
}

// Show-wide rules belong on a person's page only when that person is linked to
// the show. The main People page keeps showing every rule owned by its user.
func appearanceCampaignApplies(status voicecampaign.Status, personID string, shows []templates.AppearanceShow) bool {
	if personID == "" {
		return true
	}
	if status.PersonID != "" {
		return status.PersonID == personID
	}
	return appearanceKnownShow(shows, status.ShowID)
}

func appearanceCampaignView(status voicecampaign.Status) templates.AppearanceCampaign {
	raw, _ := json.Marshal(status)
	hash := sha256.Sum256(raw)
	return templates.AppearanceCampaign{ID: status.ID, ShowName: status.ShowName, PersonID: status.PersonID, State: status.State, CurrentVideoTitle: status.CurrentVideoTitle, LastError: status.LastError, AutoNew: status.AutoNew, Paused: status.Paused, Selected: status.Selected, Pending: status.Pending, Running: status.Running, Completed: status.Completed, Failed: status.Failed, Cancelled: status.Cancelled, Version: hex.EncodeToString(hash[:8])}
}

func HandlePeopleAppearancePreview(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, username, err := appearanceActor(c, sm, false)
		if err != nil {
			return err
		}
		req, inputErr := appearanceRequest(c.QueryParams())
		returnURL := appearanceReturnURL(c.QueryParam("return_to"), req.PersonID)
		view, err := loadAppearanceFinder(c, dbc, user, req.PersonID, "", returnURL)
		if err != nil {
			return echo.NewHTTPError(500, "could not load matching scope")
		}
		view.SelectedShowID = req.ShowID
		view.ScanExisting = req.ScanExisting
		view.AutoNew = req.AutoNew
		view.MaxVideos = req.MaxVideos
		if inputErr == nil && !appearanceKnownShow(view.Shows, req.ShowID) {
			inputErr = errors.New("choose one of this person's linked shows")
		}
		if inputErr != nil {
			view.Error = inputErr.Error()
		} else {
			preview, e := voicecampaign.New(dbc).Preview(c.Request().Context(), user, req)
			if e != nil {
				view.Error = appearancePublicError(e)
			} else {
				view.Previewed = true
				view.Existing = preview.Existing
				view.Eligible = preview.Eligible
			}
		}
		return templates.PeopleAppearancePreviewPage(view, username).Render(c.Request().Context(), c.Response())
	}
}
func appearanceKnownShow(shows []templates.AppearanceShow, id string) bool {
	for _, show := range shows {
		if show.ID == id {
			return true
		}
	}
	return false
}
func appearancePublicError(err error) string {
	if errors.Is(err, voicecampaign.ErrInvalid) {
		return err.Error()
	}
	if errors.Is(err, voicecampaign.ErrNotFound) {
		return "matching scope is unavailable"
	}
	return "could not prepare matching; try again"
}

func HandlePeopleAppearanceStart(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := appearanceActor(c, sm, true)
		if err != nil {
			return err
		}
		if err = c.Request().ParseForm(); err != nil {
			return echo.NewHTTPError(400, "invalid matching form")
		}
		req, err := appearanceRequest(c.Request().PostForm)
		if err != nil {
			return echo.NewHTTPError(400, err.Error())
		}
		view, err := loadAppearanceFinder(c, dbc, user, req.PersonID, "", c.FormValue("return_to"))
		if err != nil {
			return echo.NewHTTPError(500, "could not load matching scope")
		}
		if !appearanceKnownShow(view.Shows, req.ShowID) {
			return echo.NewHTTPError(400, "choose a linked show")
		}
		status, err := voicecampaign.New(dbc).Start(c.Request().Context(), user, req)
		if err != nil {
			return echo.NewHTTPError(400, appearancePublicError(err))
		}
		return c.Redirect(http.StatusSeeOther, view.ReturnURL+"#appearance-campaign-"+status.ID)
	}
}
func HandlePeopleAppearanceStatus(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := appearanceActor(c, sm, false)
		if err != nil {
			return err
		}
		status, err := voicecampaign.New(dbc).Get(c.Request().Context(), user, c.Param("campaign"))
		if err != nil {
			return echo.NewHTTPError(404, "matching scope not found")
		}
		view := appearanceCampaignView(status)
		c.Response().Header().Set("Cache-Control", "no-store")
		if c.QueryParam("version") == view.Version {
			return c.NoContent(http.StatusNoContent)
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.PeopleAppearanceCampaign(view, appearanceReturnURL(c.QueryParam("return_to"), status.PersonID)))
	}
}
func HandlePeopleAppearanceControl(sm *auth.SessionManager, dbc *db.DatabaseConnection, cancel bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := appearanceActor(c, sm, true)
		if err != nil {
			return err
		}
		service := voicecampaign.New(dbc)
		var status voicecampaign.Status
		if cancel {
			status, err = service.Cancel(c.Request().Context(), user, c.Param("campaign"))
		} else {
			value := c.FormValue("paused")
			if value != "true" && value != "false" {
				return echo.NewHTTPError(400, "invalid pause option")
			}
			status, err = service.SetPaused(c.Request().Context(), user, c.Param("campaign"), value == "true")
		}
		if err != nil {
			return echo.NewHTTPError(404, "matching scope not found")
		}
		return c.Redirect(http.StatusSeeOther, appearanceReturnURL(c.FormValue("return_to"), status.PersonID)+"#appearance-campaign-"+status.ID)
	}
}
