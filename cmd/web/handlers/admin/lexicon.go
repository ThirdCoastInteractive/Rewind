package admin

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/censor"
)

// RegisterCensorLexicon mounts the shared curse-word list on the admin group.
// GET /settings/lexicon reads it. POST /settings/lexicon adds or removes one word.
func RegisterCensorLexicon(adminGroup *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	templates.SetCensorLexiconLoader(func(ctx context.Context) (runtimecfg.Snapshot, error) {
		return runtimecfg.Read(ctx, dbc)
	})
	svc := lexiconStore{dbc: dbc}
	adminGroup.GET("/settings/lexicon", handleCensorLexicon(sm, svc, false))
	adminGroup.POST("/settings/lexicon", handleCensorLexicon(sm, svc, true))
}

type censorLexiconAPI interface {
	Inspect(ctx context.Context, user pgtype.UUID) (runtimecfg.Snapshot, error)
	Update(ctx context.Context, user pgtype.UUID, action, word string) (runtimecfg.Snapshot, string, error)
}

type lexiconStore struct {
	dbc *db.DatabaseConnection
}

func (s lexiconStore) Inspect(ctx context.Context, user pgtype.UUID) (runtimecfg.Snapshot, error) {
	if err := runtimecfg.RequireAdmin(ctx, s.dbc, user); err != nil {
		return nil, err
	}
	return runtimecfg.Read(ctx, s.dbc)
}

func (s lexiconStore) Update(ctx context.Context, user pgtype.UUID, action, word string) (runtimecfg.Snapshot, string, error) {
	if err := runtimecfg.RequireAdmin(ctx, s.dbc, user); err != nil {
		return nil, "", err
	}
	values, err := runtimecfg.Read(ctx, s.dbc)
	if err != nil {
		return nil, "", err
	}
	patch, message, err := changeCensorLexicon(values, action, word)
	if err != nil {
		return values, "", err
	}
	if err = runtimecfg.Save(ctx, s.dbc, user, patch); err != nil {
		return values, "", err
	}
	values["censor.extra"] = patch["censor.extra"]
	values["censor.allow"] = patch["censor.allow"]
	return values, message, nil
}

// changeCensorLexicon applies one add or remove the same way update_censor_lexicon does.
// The returned snapshot is only censor.extra and censor.allow, which exports already read.
func changeCensorLexicon(values runtimecfg.Snapshot, action, word string) (runtimecfg.Snapshot, string, error) {
	action = strings.TrimSpace(action)
	word = strings.TrimSpace(word)
	if action == "" || word == "" {
		return nil, "", fmt.Errorf("type a word to add or remove")
	}
	extra, _ := values["censor.extra"].(string)
	allow, _ := values["censor.allow"].(string)
	mild, _ := values["censor.mild"].(bool)
	restoring := (action == "add" || action == "restore") && lexiconWordRemoved(mild, extra, allow, word)
	nextExtra, nextAllow, err := censor.EditLexicon(extra, allow, action, word)
	if err != nil {
		return nil, "", err
	}
	message := "Added " + word + ". Later exports use the updated list."
	switch {
	case restoring:
		message = "Put " + word + " back. Later exports use the updated list."
	case action == "remove":
		message = "Removed " + word + ". Later exports use the updated list."
	}
	return runtimecfg.Snapshot{"censor.extra": nextExtra, "censor.allow": nextAllow}, message, nil
}

func lexiconWordRemoved(mild bool, extra, allow, word string) bool {
	for _, entry := range censor.Catalog(censor.Options{Mild: mild, Extra: extra, Allow: allow}) {
		if strings.EqualFold(entry.Word, word) && entry.Removed {
			return true
		}
	}
	return false
}

func handleCensorLexicon(sm *auth.SessionManager, svc censorLexiconAPI, write bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		var values runtimecfg.Snapshot
		var message string
		if write {
			values, message, err = svc.Update(ctx, user, c.FormValue("action"), c.FormValue("word"))
		} else {
			values, err = svc.Inspect(ctx, user)
		}
		if err != nil && strings.Contains(err.Error(), "administrator access required") {
			return echo.NewHTTPError(http.StatusForbidden, "administrator access required")
		}
		if err != nil {
			if write {
				message = lexiconUserMessage(err)
			} else {
				message = "The word list could not be loaded."
				values = nil
			}
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(
			templates.CensorWordList(values, message),
			datastar.WithSelectorID(templates.CensorWordListID),
		)
	}
}

func lexiconUserMessage(err error) string {
	if err == nil {
		return ""
	}
	switch err.Error() {
	case "type a word to add or remove", "action must be add or remove", "word is too short", "word is too long", "word is not on the filter", "word list is too long":
		return err.Error()
	default:
		return "The word list could not be saved."
	}
}
