package content

import (
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgtype"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

const studioPageSize = 30

func studioPage(raw string) int {
	page, err := strconv.Atoi(raw)
	if err != nil || page < 1 {
		return 1
	}
	if page > 1000000 {
		return 1000000
	}
	return page
}

func studioTitle(title string) string {
	if strings.TrimSpace(title) == "" {
		return "Untitled"
	}
	return title
}

func HandleStudioClips(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return studioLibrary(sm, dbc, false)
}

func HandleStudioExports(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return studioLibrary(sm, dbc, true, false)
}

// HandleStudioClipExports serves the legacy clip-only export list at /exports/clips.
func HandleStudioClipExports(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return studioLibrary(sm, dbc, true, true)
}

func studioLibrary(sm *auth.SessionManager, dbc *db.DatabaseConnection, exports bool, clipExportsOnly ...bool) echo.HandlerFunc {
	clipOnly := len(clipExportsOnly) > 0 && clipExportsOnly[0]
	return func(c echo.Context) error {
		owner, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}
		if common.DenyUnscopedLibrary(c) {
			return c.String(403, "Workspace required")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		readableVideos := make(map[string]bool)
		canReadVideo := func(id pgtype.UUID) bool {
			key := id.String()
			if allowed, ok := readableVideos[key]; ok {
				return allowed
			}
			_, accessErr := common.RequireVideo(c, q, id, plugin.ActionVideoRead)
			readableVideos[key] = accessErr == nil
			return accessErr == nil
		}
		tenant := &db.ListVideosPaginatedParams{}
		common.WithActorTenant(c, tenant)
		if builtin.OSSGuards() && !tenant.TenantID.Valid {
			tenant.TenantID = db.OSSTenant()
		}
		page := studioPage(c.QueryParam("page"))
		view := templates.StudioLibraryView{Title: "Clips", Description: "Find a saved moment and open it in the clip editor.", Username: username, Path: "/clips", Page: page}
		offset := int32((page - 1) * studioPageSize)
		if exports {
			view.Title, view.Path, view.Description = "Exports", "/exports", "Your clip and Stitch exports. Open an item to review it or download a finished file."
			limit := int32(studioPageSize + 1)
			queryOffset := offset
			if clipOnly {
				view.Title, view.Path, view.Description = "Clip exports", "/exports/clips", "Finished clip exports."
				limit, queryOffset = 1000, 0
			}
			var rows []*db.ListStudioExportsRow
			if clipOnly {
				// Page the mixed legacy query until this requested clip page and one lookahead
				// item are authorized. This avoids both a fixed global cap and paging before
				// the video-read check.
				want := int32(page*studioPageSize + 1)
				for {
					batch, pageErr := q.ListStudioExports(ctx, &db.ListStudioExportsParams{OwnerID: owner, TenantID: tenant.TenantID, PageLimit: limit, PageOffset: queryOffset})
					if pageErr != nil {
						return c.String(500, "Unable to load exports")
					}
					for _, candidate := range batch {
						if candidate.Kind != "clip" {
							continue
						}
						if !canReadVideo(candidate.VideoID) {
							continue
						}
						rows = append(rows, candidate)
						if int32(len(rows)) >= want {
							break
						}
					}
					queryOffset += int32(len(batch))
					if int32(len(rows)) >= want || len(batch) < int(limit) {
						break
					}
				}
			} else {
				rows, err = q.ListStudioExports(ctx, &db.ListStudioExportsParams{OwnerID: owner, TenantID: tenant.TenantID, PageLimit: limit, PageOffset: queryOffset})
			}
			if err != nil {
				return c.String(500, "Unable to load exports")
			}
			if clipOnly {
				start := (page - 1) * studioPageSize
				if start > len(rows) {
					rows = nil
				} else {
					end := start + studioPageSize
					view.HasNext = end < len(rows)
					if end > len(rows) {
						end = len(rows)
					}
					rows = rows[start:end]
				}
			}
			if !clipOnly {
				view.HasNext = len(rows) > studioPageSize
			}
			if !clipOnly && view.HasNext {
				rows = rows[:studioPageSize]
			}
			eligible := make([]*db.ListStudioExportsRow, 0, len(rows))
			clipIDs, stitchIDs := make([]pgtype.UUID, 0), make([]pgtype.UUID, 0)
			for _, row := range rows {
				if row.Kind == "clip" {
					if !canReadVideo(row.VideoID) {
						continue
					}
				} else if !stitch_api.CanListExport(c, dbc, row.ID) {
					continue
				}
				eligible = append(eligible, row)
				if row.Kind == "clip" {
					clipIDs = append(clipIDs, row.ID)
				} else {
					stitchIDs = append(stitchIDs, row.ID)
				}
			}
			clipUploads, err := listYouTubeUploadViews(ctx, dbc, "clip", clipIDs)
			if err != nil {
				return c.String(500, "Unable to load YouTube upload status")
			}
			stitchUploads, err := listYouTubeUploadViews(ctx, dbc, "stitch", stitchIDs)
			if err != nil {
				return c.String(500, "Unable to load YouTube upload status")
			}
			for _, row := range eligible {
				item := templates.StudioLibraryItem{Title: studioTitle(row.Title), Status: row.Status, Detail: row.Kind + " · " + row.CreatedAt.Time.Format("Jan 2, 2006")}
				if row.Kind == "clip" {
					item.YouTubeUpload = clipUploads[row.ID.String()]
				} else {
					item.YouTubeUpload = stitchUploads[row.ID.String()]
				}
				if row.Kind == "clip" {
					item.URL = fmt.Sprintf("/videos/%s/cut?clip=%s", row.VideoID.String(), row.ClipID.String())
				} else {
					item.URL = "/stitch"
				}
				if row.Status == "ready" && item.YouTubeUpload.FileDeletedAt == nil {
					if row.Kind == "clip" {
						item.DownloadURL = "/api/clip-exports/" + row.ID.String() + "/download"
					} else {
						item.DownloadURL = "/api/stitch/" + row.ID.String() + "/download"
					}
				}
				view.Items = append(view.Items, item)
			}
		} else {
			filterOwner := owner
			view.Query = strings.TrimSpace(c.QueryParam("q"))
			view.CanBrowseShared = builtin.OSSGuards()
			view.Scope = "mine"
			if c.QueryParam("scope") == "all" && view.CanBrowseShared {
				filterOwner = pgtype.UUID{}
				view.Scope = "all"
				view.Description = "Shared clips from the archive."
				tenant.TenantID = db.OSSTenant()
			}
			view.Archived = view.Scope == "mine" && c.QueryParam("archived") == "1"
			rows, err := q.ListStudioClips(ctx, &db.ListStudioClipsParams{
				OwnerID: filterOwner, TenantID: tenant.TenantID, Archived: view.Archived, SearchText: view.Query,
				PageLimit: studioPageSize + 1, PageOffset: offset,
			})
			if err != nil {
				return c.String(500, "Unable to load clips")
			}
			view.HasNext = len(rows) > studioPageSize
			if view.HasNext {
				rows = rows[:studioPageSize]
			}
			for _, row := range rows {
				if !canReadVideo(row.VideoID) {
					continue
				}
				item := templates.StudioLibraryItem{ID: row.ID.String(), Title: studioTitle(row.Title), Detail: fmt.Sprintf("%s · %.1f seconds", row.VideoTitle, row.Duration), URL: fmt.Sprintf("/videos/%s/cut?clip=%s", row.VideoID.String(), row.ID.String()), ThumbnailURL: "/api/videos/" + row.VideoID.String() + "/thumbnail"}
				if row.CreatedBy != owner {
					item.CopyURL = "/api/clips/" + row.ID.String() + "/copy"
				}
				view.Items = append(view.Items, item)
			}
		}
		if c.QueryParam("results") == "1" {
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			if err := sse.PatchElementTempl(templates.StudioLibraryResults(view), datastar.WithSelectorID("studio-library-results")); err != nil {
				return err
			}
			if err := sse.PatchSignals([]byte(`{"studioLibraryLoading":false,"studioLibraryFailed":false}`)); err != nil {
				return err
			}
			params := c.QueryParams()
			params.Del("results")
			params.Del("datastar")
			href := view.Path
			if len(params) > 0 {
				href += "?" + params.Encode()
			}
			encoded, _ := json.Marshal(href)
			return sse.ExecuteScript("window.RewindStudioLibrary?.applied(" + string(encoded) + ")")
		}
		return templates.StudioLibrary(view).Render(ctx, c.Response())
	}
}
