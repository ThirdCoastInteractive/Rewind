package content

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/videoshows"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type videoShowMutation struct {
	ShowCreatorID string `json:"show_creator_id"`
	EpisodeNumber string `json:"episode_number"`
	EpisodeDate   string `json:"episode_date"`
}

func parseVideoShowEpisode(raw string) (*int32, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < 0 {
		return nil, errors.New("episode number must be a non-negative integer")
	}
	value := int32(n)
	return &value, nil
}

func HandleVideoShowOptions(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		videoID, _, err := editableShowVideo(c, sm, dbc)
		if err != nil {
			return err
		}
		options, err := showOptionsForQuery(c.Request().Context(), dbc, c.QueryParam("q"))
		if err != nil {
			return echo.NewHTTPError(500, "could not search shows")
		}
		common.SetSSEHeaders(c)
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.VideoShowOptions(videoID.String(), options), datastar.WithSelectorID("video-show-options"))
	}
}

func HandleVideoShowLink(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return videoShowMutationHandler(sm, dbc, false)
}
func HandleVideoShowUnlink(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return videoShowMutationHandler(sm, dbc, true)
}

func videoShowMutationHandler(sm *auth.SessionManager, dbc *db.DatabaseConnection, unlink bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		var in videoShowMutation
		if err := datastar.ReadSignals(c.Request(), &in); err != nil {
			return echo.NewHTTPError(400, "invalid show update")
		}
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return echo.NewHTTPError(401, "login required")
		}
		videoID, video, err := editableShowVideo(c, sm, dbc)
		if err != nil {
			return err
		}
		showID, err := common.ParseUUID(strings.TrimSpace(in.ShowCreatorID))
		if err != nil || !showID.Valid {
			return patchShowMutationError(c, dbc, videoID, video.Title, "Choose a show.")
		}
		service := videoshows.New(dbc.Pool)
		ctx := c.Request().Context()
		if unlink {
			_, err = service.Unlink(ctx, videoID, showID, video.TenantID, false)
		} else {
			link := videoshows.LinkInput{VideoID: videoID, ShowCreatorID: showID, TenantID: video.TenantID, Source: "manual", CreatedBy: userID.String()}
			link.EpisodeNumber, err = parseVideoShowEpisode(in.EpisodeNumber)
			if err != nil {
				return patchShowMutationError(c, dbc, videoID, video.Title, err.Error())
			}
			if d := strings.TrimSpace(in.EpisodeDate); d != "" {
				parsed, parseErr := time.Parse("2006-01-02", d)
				if parseErr != nil {
					return patchShowMutationError(c, dbc, videoID, video.Title, "Enter a valid episode date.")
				}
				link.EpisodeDate = &parsed
			}
			_, err = service.Link(ctx, link, false)
		}
		if err != nil {
			slog.Warn("update video show link", "error", err, "video_id", videoID, "show_id", showID)
			return patchShowMutationError(c, dbc, videoID, video.Title, "Could not update this show link.")
		}
		form := loadVideoShow(ctx, dbc, videoID, video.Title)
		common.SetSSEHeaders(c)
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.VideoShowEditor(videoID.String(), form), datastar.WithSelectorID("video-shows"))
	}
}

func patchShowMutationError(c echo.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, title, notice string) error {
	form := loadVideoShow(c.Request().Context(), dbc, videoID, title)
	form.Notice = notice
	common.SetSSEHeaders(c)
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.VideoShowEditor(videoID.String(), form), datastar.WithSelectorID("video-shows"))
}

func editableShowVideo(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) (pgtype.UUID, *db.Video, error) {
	if _, _, err := common.RequireSessionUser(c, sm); err != nil {
		return pgtype.UUID{}, nil, echo.NewHTTPError(401, "login required")
	}
	videoID, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return pgtype.UUID{}, nil, err
	}
	video, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoID, plugin.ActionVideoWrite)
	if err != nil || video == nil {
		return pgtype.UUID{}, nil, echo.NewHTTPError(404, "video not found")
	}
	return videoID, video, nil
}

func showOptionsForQuery(ctx context.Context, dbc *db.DatabaseConnection, query string) ([]templates.VideoShowOption, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	rows, err := dbc.Pool.Query(ctx, showCandidateColumns+` WHERE c.archived_at IS NULL AND NOT EXISTS (SELECT 1 FROM people p WHERE p.creator_id=c.id AND p.merged_into IS NULL) AND lower(c.name) LIKE lower($1) ORDER BY lower(c.name),c.id LIMIT 40`, "%"+query+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []templates.VideoShowOption
	for rows.Next() {
		pick, err := scanShowPick(rows)
		if err != nil {
			return nil, err
		}
		if !pick.Archived && !pick.Person && !pick.Channel {
			out = append(out, templates.VideoShowOption{ID: pick.ID, Name: pick.Name})
		}
	}
	return out, rows.Err()
}
