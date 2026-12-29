package stitch_api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// errStitchShareOwner is the add/remove denial for anyone who is not the project creator.
var errStitchShareOwner = errors.New("only the project owner can add or remove editors")

// RegisterStitchShare registers the stitch project share fragment.
// GET lists the owner and editors. POST /share grants an editor. POST /unshare removes one.
func RegisterStitchShare(apiGroup *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	apiGroup.GET("/stitch/projects/:id/share", stitchShareGet(sm, dbc))
	apiGroup.POST("/stitch/projects/:id/share", stitchShareAdd(sm, dbc))
	apiGroup.POST("/stitch/projects/:id/unshare", stitchShareRemove(sm, dbc))
}

func stitchShareGet(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		return renderStitchShare(c, sm, dbc, "")
	}
}

func stitchShareAdd(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		return renderStitchShare(c, sm, dbc, "add")
	}
}

func stitchShareRemove(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		return renderStitchShare(c, sm, dbc, "remove")
	}
}

func renderStitchShare(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, mutate string) error {
	viewer, _, err := editorUser(c, sm, dbc)
	if err != nil {
		return err
	}
	project, err := editorID(c)
	if err != nil {
		return err
	}
	var problem error
	if mutate != "" {
		problem = mutateStitchShare(c, dbc, viewer, project, mutate)
	}
	view, err := loadStitchShare(c, dbc, viewer, project)
	if err != nil {
		view = templates.StitchShareView{ProjectID: project.String(), Error: stitchShareClientMessage(err, false)}
	} else if problem != nil {
		view.Error = stitchShareClientMessage(problem, true)
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
		templates.StitchShareFragment(view),
		datastar.WithSelectorID("stitch-share"),
	)
}

func loadStitchShare(c echo.Context, dbc *db.DatabaseConnection, viewer, project pgtype.UUID) (templates.StitchShareView, error) {
	if _, err := ReadProject(c, dbc, viewer, project); err != nil {
		return templates.StitchShareView{}, err
	}
	ctx := c.Request().Context()
	ownerID, err := stitch.NewStore(dbc).ResolveOwner(ctx, viewer, project)
	if err != nil {
		return templates.StitchShareView{}, err
	}
	q := dbc.Queries(ctx)
	owner, err := q.SelectUserByID(ctx, ownerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return templates.StitchShareView{}, fmt.Errorf("project not found")
		}
		return templates.StitchShareView{}, err
	}
	if owner == nil {
		return templates.StitchShareView{}, fmt.Errorf("project not found")
	}
	editors, err := q.ListStitchProjectEditors(ctx, project)
	if err != nil {
		return templates.StitchShareView{}, err
	}
	if editors == nil {
		editors = []string{}
	}
	return templates.StitchShareView{
		ProjectID: project.String(),
		Owner:     owner.UserName,
		Editors:   editors,
		CanManage: ownerID.Valid && ownerID.Bytes == viewer.Bytes,
		Loaded:    true,
	}, nil
}

// mutateStitchShare grants or revokes an editor. Only the project creator can change grants.
// Add uses stitch.ValidateEditorGrantTarget. Remove does not, matching unshare_stitch_project.
func mutateStitchShare(c echo.Context, dbc *db.DatabaseConnection, viewer, project pgtype.UUID, mutate string) error {
	if _, err := ReadProject(c, dbc, viewer, project); err != nil {
		return err
	}
	username, err := stitchShareUsername(c)
	if err != nil {
		return err
	}
	if username == "" {
		return fmt.Errorf("username is required")
	}
	ctx := c.Request().Context()
	q := dbc.Queries(ctx)
	createdBy, err := q.StitchProjectCreatedBy(ctx, project)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("project not found")
		}
		return err
	}
	if !createdBy.Valid || createdBy.Bytes != viewer.Bytes {
		return errStitchShareOwner
	}
	user, err := q.SelectUserByUserName(ctx, username)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("user not found")
		}
		return err
	}
	if user == nil {
		return fmt.Errorf("user not found")
	}
	if mutate == "add" {
		if err = stitch.ValidateEditorGrantTarget(viewer, createdBy, user.ID); err != nil {
			return err
		}
		return q.InsertStitchEditorGrant(ctx, &db.InsertStitchEditorGrantParams{ProjectID: project, UserID: user.ID})
	}
	return q.DeleteStitchEditorGrant(ctx, &db.DeleteStitchEditorGrantParams{ProjectID: project, UserID: user.ID})
}

func stitchShareUsername(c echo.Context) (string, error) {
	req := c.Request()
	req.Body = http.MaxBytesReader(c.Response(), req.Body, 32<<10)
	ct := req.Header.Get(echo.HeaderContentType)
	if strings.HasPrefix(ct, echo.MIMEApplicationJSON) {
		var body struct {
			Username string `json:"username"`
		}
		dec := json.NewDecoder(req.Body)
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("invalid share form")
		}
		return strings.TrimSpace(body.Username), nil
	}
	if err := req.ParseForm(); err != nil {
		return "", fmt.Errorf("invalid share form")
	}
	return strings.TrimSpace(req.PostForm.Get("username")), nil
}

func stitchShareClientMessage(err error, saved bool) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, stitch.ErrNotFound) || errors.Is(err, stitch.ErrNoAccess) {
		return "You do not have access to sharing for this project."
	}
	if msg := stitch.SafeClientMessage(err); msg != "" {
		return msg
	}
	if saved {
		return "Sharing could not be updated."
	}
	return "Sharing could not be loaded."
}
