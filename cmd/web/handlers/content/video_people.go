package content

import (
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"net/http"
	"strings"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleVideoPeople loads a bounded face gallery without replacing the video player.
func HandleVideoPeople(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := appearanceActor(c, sm, false); err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if _, err = common.RequireVideoPreviewMetadata(c, dbc.Queries(c.Request().Context()), id, plugin.ActionVideoRead); err != nil {
			return err
		}
		canWrite := true
		if g := plugin.Guards(); g != nil {
			canWrite = g.Allow(c.Request().Context(), common.ActorFrom(c), plugin.ActionVideoWrite, id.String())
		}
		page := peoplePageNumber(c.QueryParam("page"))
		rows, err := dbc.Pool.Query(c.Request().Context(), `WITH faces AS (
   SELECT DISTINCT ON (COALESCE(f.person_id,f.id)) f.id,COALESCE(p.id::text,'') person_id,COALESCE(p.name,'') name,f.sample_ts
   FROM face_observations f JOIN face_index_sets s ON s.id=f.set_id
   LEFT JOIN people p ON p.id=f.person_id
   WHERE s.video_id=$1 AND s.active AND s.status='succeeded' AND f.eligible AND NOT f.dismissed
   AND (f.person_id IS NULL OR (p.merged_into IS NULL AND NOT p.hidden))
   ORDER BY COALESCE(f.person_id,f.id),f.sample_ts,f.id
  ) SELECT id::text,person_id,name,sample_ts FROM faces ORDER BY sample_ts,id LIMIT 25 OFFSET $2`, id, (page-1)*24)
		if err != nil {
			return err
		}
		defer rows.Close()
		faces := []templates.VideoPersonFace{}
		for rows.Next() {
			var f templates.VideoPersonFace
			if err = rows.Scan(&f.ID, &f.PersonID, &f.Name, &f.At); err != nil {
				return err
			}
			faces = append(faces, f)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		more := len(faces) > 24
		if more {
			faces = faces[:24]
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.VideoPeople(id.String(), faces, canWrite, more, page))
	}
}

// HandleVideoFaceName assigns an ungrouped detection or creates its named identity.
func HandleVideoFaceName(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := appearanceActor(c, sm, true); err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		f, err := q.GetFaceObservation(ctx, id)
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "face not found")
		}
		video, err := common.RequireVideoPreviewMetadata(c, q, f.VideoID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		path, duration := "", 0.0
		if video.VideoPath != nil {
			path = *video.VideoPath
		}
		if video.DurationSeconds != nil {
			duration = float64(*video.DurationSeconds)
		}
		asset, err := frames.Resolve(video.ID.String(), path, duration)
		if err != nil {
			return err
		}
		patch := func(message string, matches []templates.PersonDirectory) error {
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.VideoFaceName(id.String(), c.FormValue("name"), message, matches))
		}
		if f.AssetFingerprint == "" || frames.MediaFingerprint(asset) != f.AssetFingerprint {
			return patch("This video changed. Refresh its face scan before assigning.", nil)
		}
		name, err := normalizePersonName(c.FormValue("name"))
		if err != nil {
			return patch(err.Error(), nil)
		}
		// Resolve aliases exactly as the gallery does; substring completions are never assignments.
		var matches []templates.PersonDirectory
		rows, err := sqlcQueries(dbc.Pool).VideoPeopleHandleVideoFaceNameArgs(ctx, name)
		if err != nil {
			return err
		}
		for _, sqlcRow := range rows {
			var p templates.PersonDirectory
			if err = func() error {
				if sqlcRow == nil {
					return nil
				}
				if err := sqlcAssign(&p.ID, sqlcRow.PID); err != nil {
					return err
				}
				if err := sqlcAssign(&p.Name, sqlcRow.Name); err != nil {
					return err
				}
				return nil
			}(); err != nil {
				break
			}
			matches = append(matches, p)
		}
		if err != nil {
			return err
		}
		if err = err; err != nil {
			return err
		}
		target := strings.TrimSpace(c.FormValue("person_id"))
		var person pgtype.UUID
		if target != "" {
			for _, p := range matches {
				if p.ID == target {
					person, err = vision.UUID(target)
					name = p.Name
					break
				}
			}
			if !person.Valid {
				return patch("The matching person changed. Check the name again.", nil)
			}
			if err = authorizePersonMutation(c, dbc, person); err != nil {
				return err
			}
			// Verify tenant membership without fetching video metadata or permitting cross-library assignment.
			var foreign bool
			err = func() error {
				v, err := sqlcQueries(dbc.Pool).VideoPeopleHandleVideoFaceName2Args(ctx, person, peopleTenant(c))
				if err != nil {
					return err
				}
				if err = sqlcAssign(&foreign, v); err != nil {
					return err
				}
				return nil
			}()
			if err != nil {
				return err
			}
			if foreign {
				return echo.NewHTTPError(http.StatusForbidden, "person is outside this library")
			}
		} else if len(matches) > 0 {
			return patch("This person already exists. Confirm the assignment.", matches)
		}
		person, err = vision.NameUnassignedFace(ctx, dbc, id, person, name)
		if err != nil {
			return patch("This detection or name changed. Refresh people and try again.", nil)
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.VideoFaceNameSaved(id.String(), person.String(), name))
	}
}
