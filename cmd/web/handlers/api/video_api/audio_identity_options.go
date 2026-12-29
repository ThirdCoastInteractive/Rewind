package video_api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const speakerIdentityWikiSearchRunes = 120

// HandleSpeakerIdentityWikiOptions returns bounded wiki choices in the video tenant.
func HandleSpeakerIdentityWikiOptions(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		video, err := common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoRead)
		if err != nil {
			return err
		}
		query := boundedSpeakerIdentityWikiQuery(c.QueryParam("q"))
		tree, slug := speakeridentity.CompleteWikiLink(c.QueryParam("selected_tree"), c.QueryParam("selected_slug"))
		if tree == "" && slug == "" {
			personTree, personSlug, wikiErr := speakerPersonWikiPair(ctx, dbc, c.QueryParam("person_id"))
			if wikiErr != nil {
				return wikiErr
			}
			tree, slug = resolveSpeakerWikiSelection(tree, slug, personTree, personSlug)
		}
		options, err := speakerIdentityWikiOptions(ctx, dbc, video, query, tree, slug)
		if err != nil {
			return err
		}
		if c.QueryParam("render") == "1" {
			component := templates.SpeakerIdentityWikiOptions(options, tree, slug)
			selector := "speaker-identity-wiki-options"
			if c.QueryParam("surface") == "dialog" {
				component = templates.SpeakerIdentityDialogWikiOptions(options, tree, slug)
				selector = "speaker-identity-dialog-wiki"
			}
			return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(
				component,
				datastar.WithSelectorID(selector),
			)
		}
		return c.JSON(http.StatusOK, options)
	}
}

const speakerPersonWikiQuery = `
		SELECT ` + speakerPersonWikiTreeSQL + `, ` + speakerPersonWikiSlugSQL + `
		FROM people p
		WHERE p.id = $1`

func speakerPersonWikiPair(ctx context.Context, dbc *db.DatabaseConnection, personID string) (string, string, error) {
	personID = strings.TrimSpace(personID)
	if personID == "" {
		return "", "", nil
	}
	var id pgtype.UUID
	if err := id.Scan(personID); err != nil || !id.Valid {
		return "", "", nil
	}
	if dbc == nil || dbc.Pool == nil {
		return "", "", fmt.Errorf("video or database is unavailable")
	}
	var tree, slug string
	err := dbc.Pool.QueryRow(ctx, speakerPersonWikiQuery, id).Scan(&tree, &slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	tree, slug = speakeridentity.CompleteWikiLink(tree, slug)
	return tree, slug, nil
}

func resolveSpeakerWikiSelection(tree, slug, personTree, personSlug string) (string, string) {
	tree = strings.TrimSpace(tree)
	slug = strings.TrimSpace(slug)
	if tree != "" || slug != "" {
		return tree, slug
	}
	personTree = strings.TrimSpace(personTree)
	personSlug = strings.TrimSpace(personSlug)
	if personTree == "" || personSlug == "" {
		return "", ""
	}
	return personTree, personSlug
}

func boundedSpeakerIdentityWikiQuery(raw string) string {
	raw = strings.TrimSpace(raw)
	if utf8.RuneCountInString(raw) <= speakerIdentityWikiSearchRunes {
		return raw
	}
	runes := []rune(raw)
	return string(runes[:speakerIdentityWikiSearchRunes])
}
