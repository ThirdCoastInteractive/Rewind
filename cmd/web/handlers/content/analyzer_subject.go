package content

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
)

// HandleAnalyzerChapters serves POST /channels/analyze/chapters.
// The join registers that route; this handler does not mount itself.
func HandleAnalyzerChapters(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return c.Redirect(302, "/login")
		}
		if err := c.Request().ParseForm(); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid form")
		}
		name := strings.TrimSpace(c.Request().PostFormValue("name"))
		ids := parseChapterVideoIDs(analyzer.CapIDs(c.Request().PostForm["video_id"]))
		if err := enqueueChapterJobs(c.Request().Context(), dbc, ids); err != nil {
			slog.Error("analyzer chapter enqueue", "error", err)
			return echo.NewHTTPError(http.StatusInternalServerError, "could not queue chapters")
		}
		return c.Redirect(302, "/channels/analyze?name="+url.QueryEscape(name))
	}
}

func parseChapterVideoIDs(raw []string) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, len(raw))
	seen := make(map[[16]byte]struct{}, len(raw))
	for _, s := range raw {
		var id pgtype.UUID
		if err := id.Scan(s); err != nil || !id.Valid {
			continue
		}
		if _, ok := seen[id.Bytes]; ok {
			continue
		}
		seen[id.Bytes] = struct{}{}
		out = append(out, id)
	}
	return out
}

func enqueueChapterJobs(ctx context.Context, dbc *db.DatabaseConnection, ids []pgtype.UUID) error {
	if len(ids) == 0 || dbc == nil {
		return nil
	}
	if len(ids) > 25 {
		ids = ids[:25]
	}
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := sqlcQueries(tx).EnqueueChapterJobsArgs(ctx, ids, contextwindow.PromptVersion); err != nil {
		return err
	}
	if err := sqlcQueries(tx).RequeueChapterJobsArgs(ctx, ids, contextwindow.PromptVersion); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
