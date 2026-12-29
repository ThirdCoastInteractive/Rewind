package content

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

// HandlePersonNameOptions returns bounded name and public alias completions without loading profiles.
func HandlePersonNameOptions(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := appearanceActor(c, sm, false); err != nil {
			return err
		}
		if common.DenyUnscopedLibrary(c) {
			return echo.NewHTTPError(http.StatusForbidden)
		}
		field := c.QueryParam("field")
		if _, err := uuid.Parse(field); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid field")
		}
		query := strings.TrimSpace(c.QueryParam("q"))
		if len(query) > 320 {
			return echo.NewHTTPError(http.StatusBadRequest, "name is too long")
		}
		rows, err := dbc.Pool.Query(c.Request().Context(), `SELECT p.id::text,p.name FROM people p
   WHERE p.merged_into IS NULL AND NOT p.hidden AND btrim(p.name)<>''
   AND (p.name ILIKE '%'||$1||'%' OR EXISTS(SELECT 1 FROM person_aliases a WHERE a.person_id=p.id AND NOT a.offensive AND a.alias ILIKE '%'||$1||'%'))
   AND (NOT EXISTS(SELECT 1 FROM face_observations f WHERE f.person_id=p.id) OR EXISTS(
     SELECT 1 FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id JOIN videos v ON v.id=s.video_id
     WHERE f.person_id=p.id AND v.deleted_at IS NULL AND COALESCE(v.tenant_id,'00000000-0000-0000-0000-000000000000'::uuid)=$2))
   ORDER BY (lower(p.name)=lower($1)) DESC,lower(p.name),p.id LIMIT 12`, query, peopleTenant(c))
		if err != nil {
			return err
		}
		defer rows.Close()
		options := []templates.PersonDirectory{}
		for rows.Next() {
			var p templates.PersonDirectory
			if err = rows.Scan(&p.ID, &p.Name); err != nil {
				return err
			}
			options = append(options, p)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.PersonNameOptions(field, query, options))
	}
}
