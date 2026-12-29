package content

import (
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

// HandlePersonHide hides or restores a person without changing its evidence.
func HandlePersonHide(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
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
		hidden := c.FormValue("hidden") == "true"
		result, err := dbc.Pool.Exec(c.Request().Context(), `UPDATE people SET hidden=$2,revision=revision+1 WHERE id=$1 AND merged_into IS NULL`, id, hidden)
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not update person")
		}
		if result.RowsAffected() == 0 {
			return echo.NewHTTPError(http.StatusNotFound, "person not found")
		}
		return c.Redirect(http.StatusSeeOther, "/people")
	}
}

// A scoped plugin user can mutate a person only when every affected video
// grants write access. Local OSS has no video-level guard and retains support
// for named records with no appearances.
func authorizePersonMutation(c echo.Context, dbc *db.DatabaseConnection, id pgtype.UUID) error {
	if common.DenyUnscopedLibrary(c) {
		return echo.NewHTTPError(http.StatusForbidden, "library access is required")
	}
	if builtin.OSSGuards() {
		return nil
	}
	rows, err := dbc.Pool.Query(c.Request().Context(), `
		SELECT video_id::text FROM video_speaker_identities WHERE person_id=$1
		UNION SELECT m.video_id::text FROM voice_auto_matches m JOIN voice_profiles p ON p.id=m.profile_id WHERE p.person_id=$1
		UNION SELECT r.video_id::text FROM voice_profile_references r JOIN voice_profiles p ON p.id=r.profile_id WHERE p.person_id=$1
		UNION SELECT fsi.video_id::text FROM face_observations f JOIN face_index_sets fsi ON fsi.id=f.set_id WHERE f.person_id=$1
		UNION SELECT video_id::text FROM speaker_match_proposals WHERE person_id=$1
		UNION SELECT video_id::text FROM speaker_match_rejections WHERE person_id=$1
		UNION SELECT video_id::text FROM face_corrections WHERE person_id=$1`, id)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "could not authorize person")
	}
	defer rows.Close()
	seen := map[string]struct{}{}
	for rows.Next() {
		var videoID string
		if err := rows.Scan(&videoID); err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not authorize person")
		}
		videoID = strings.TrimSpace(videoID)
		if videoID == "" {
			continue
		}
		seen[videoID] = struct{}{}
		if !plugin.Guards().Allow(c.Request().Context(), common.ActorFrom(c), plugin.ActionVideoWrite, videoID) {
			return echo.NewHTTPError(http.StatusForbidden, "write access to every affected video is required")
		}
	}
	if err := rows.Err(); err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "could not authorize person")
	}
	if len(seen) == 0 {
		return echo.NewHTTPError(http.StatusForbidden, "person has no accessible library evidence")
	}
	return nil
}
