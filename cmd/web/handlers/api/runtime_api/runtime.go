// Package runtime_api exposes authenticated operational settings and model controls.
package runtime_api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Register installs session-authenticated settings and model endpoints.
func Register(e *echo.Echo, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	live := plugin.LiveIngest() != nil
	guard := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			id, _, err := common.RequireSessionUser(c, sm)
			if err != nil {
				return echo.NewHTTPError(401, "authentication required")
			}
			if err := runtimecfg.RequireAdmin(c.Request().Context(), dbc, id); err != nil {
				return echo.NewHTTPError(403, "administrator access required")
			}
			return next(c)
		}
	}
	render := func(c echo.Context, message string) error {
		ctx := c.Request().Context()
		values, err := runtimecfg.Read(ctx, dbc)
		if err != nil {
			return err
		}
		consumers, err := dbc.Queries(ctx).ListRuntimeConsumers(ctx)
		if err != nil {
			return err
		}
		consumers = runtimecfg.LiveConsumers(consumers, time.Now())
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.LiveSettings(values, consumers, message))
	}
	e.GET("/api/settings/live", func(c echo.Context) error {
		if c.QueryParam("render") == "1" {
			return render(c, "")
		}
		ctx := c.Request().Context()
		values, err := runtimecfg.Read(ctx, dbc)
		if err != nil {
			return err
		}
		saved, err := dbc.Queries(ctx).ListRuntimeSettings(ctx)
		if err != nil {
			return err
		}
		consumers, err := dbc.Queries(ctx).ListRuntimeConsumers(ctx)
		if err != nil {
			return err
		}
		consumers = runtimecfg.LiveConsumers(consumers, time.Now())
		return c.JSON(200, map[string]any{"definitions": runtimecfg.Registry, "effective": values, "saved": saved, "services": consumers, "deployment_managed": []string{"container images", "GPU passthrough", "mounts", "ports", "database credentials", "bootstrap secrets"}})
	}, guard)
	e.PUT("/api/settings/live", func(c echo.Context) error {
		var in runtimecfg.Snapshot
		decoder := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, 64<<10))
		decoder.UseNumber()
		if err := decoder.Decode(&in); err != nil {
			return echo.NewHTTPError(400, "invalid settings object")
		}
		for key := range in {
			if !live && modelruntime.WorkspaceSetting(key) {
				return echo.NewHTTPError(http.StatusConflict, "Use Models to change processing settings and tested defaults.")
			}
		}
		id, _, _ := common.RequireSessionUser(c, sm)
		if err := runtimecfg.Save(c.Request().Context(), dbc, id, in); err != nil {
			return echo.NewHTTPError(400, err.Error())
		}
		return c.JSON(200, map[string]string{"status": "saved"})
	}, guard)
	e.POST("/api/settings/censor-lexicon", func(c echo.Context) error {
		ctx := c.Request().Context()
		values, err := runtimecfg.Read(ctx, dbc)
		if err != nil {
			return err
		}
		extra, allow, err := censor.EditLexicon(snapshotString(values["censor.extra"]), snapshotString(values["censor.allow"]), c.QueryParam("action"), c.QueryParam("word"))
		if err != nil {
			return render(c, err.Error())
		}
		id, _, _ := common.RequireSessionUser(c, sm)
		if err = runtimecfg.Save(ctx, dbc, id, runtimecfg.Snapshot{"censor.extra": extra, "censor.allow": allow}); err != nil {
			return render(c, err.Error())
		}
		word := strings.TrimSpace(c.QueryParam("word"))
		message := "Added " + word + ". Later exports use the updated list."
		switch c.QueryParam("action") {
		case "remove":
			message = "Removed " + word + ". Later exports use the updated list."
		case "restore":
			message = "Put " + word + " back. Later exports use the updated list."
		}
		return render(c, message)
	}, guard)
	e.PUT("/api/settings/live/:key", func(c echo.Context) error {
		key := c.Param("key")
		if !live && modelruntime.WorkspaceSetting(key) {
			return echo.NewHTTPError(http.StatusConflict, "Use Models to change processing settings and tested defaults.")
		}
		raw := c.QueryParam("value")
		var value any = raw
		for _, d := range runtimecfg.Registry {
			if d.Key == key {
				switch d.Kind {
				case "boolean":
					v, err := strconv.ParseBool(raw)
					if err != nil {
						return render(c, "Invalid boolean")
					}
					value = v
				case "number":
					if !d.Fractional() {
						if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
							value = n
							break
						}
					}
					if key == runtimecfg.LibraryMaxBytes {
						value = json.Number(raw)
						break
					}
					v, err := strconv.ParseFloat(raw, 64)
					if err != nil {
						return render(c, "Invalid number")
					}
					value = v
				}
			}
		}
		id, _, _ := common.RequireSessionUser(c, sm)
		if err := runtimecfg.Save(c.Request().Context(), dbc, id, runtimecfg.Snapshot{key: value}); err != nil {
			return render(c, err.Error())
		}
		return render(c, "Saved. Services apply changes at their next job or checkpoint.")
	}, guard)
	if !live {
		return
	}
	e.GET("/api/models", func(c echo.Context) error {
		result, err := modelruntime.Request(c.Request().Context(), "/v1/models", nil)
		if err != nil {
			return echo.NewHTTPError(503, err.Error())
		}
		return c.Blob(200, "application/json", result)
	}, guard)
	e.POST("/api/models/operations", func(c echo.Context) error {
		var in struct {
			Runtime       string `json:"runtime"`
			Model         string `json:"model"`
			Action        string `json:"action"`
			AcceptLicense bool   `json:"accept_license"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, 8192)).Decode(&in); err != nil {
			return echo.NewHTTPError(400, "invalid operation")
		}
		id, _, _ := common.RequireSessionUser(c, sm)
		op, err := modelruntime.Enqueue(c.Request().Context(), dbc, id, in.Runtime, in.Model, in.Action, map[string]any{"accept_license": in.AcceptLicense})
		if err != nil {
			return echo.NewHTTPError(400, err.Error())
		}
		return c.JSON(202, op)
	}, guard)
	e.POST("/api/models/action", func(c echo.Context) error {
		id, _, _ := common.RequireSessionUser(c, sm)
		_, err := modelruntime.Enqueue(c.Request().Context(), dbc, id, c.QueryParam("runtime"), c.QueryParam("model"), c.QueryParam("action"), map[string]any{"accept_license": c.QueryParam("accept_license") == "true"})
		message := "Model operation queued. Progress appears below."
		if err != nil {
			message = err.Error()
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.ModelActionStatus(message))
	}, guard)
	e.POST("/api/models/assign", func(c echo.Context) error {
		ctx := c.Request().Context()
		id, _, _ := common.RequireSessionUser(c, sm)
		key, model := c.QueryParam("key"), c.QueryParam("model")
		if !modelruntime.IsModelAssignment(key) {
			return echo.NewHTTPError(400, "Unsupported assignment")
		}
		inventory, err := modelruntime.Request(ctx, "/v1/models", nil)
		if err != nil {
			return echo.NewHTTPError(503, "Model runtime unavailable")
		}
		if err = validateAssignment(inventory, key, model); err != nil {
			return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.ModelActionStatus(err.Error()))
		}
		if err = runtimecfg.Save(ctx, dbc, id, runtimecfg.Snapshot{key: model}); err != nil {
			return echo.NewHTTPError(400, err.Error())
		}
		return render(c, "Assigned "+model+". Applies to subsequent work.")
	}, guard)
	e.POST("/settings/models", func(c echo.Context) error {
		id, _, _ := common.RequireSessionUser(c, sm)
		_, err := modelruntime.Enqueue(c.Request().Context(), dbc, id, c.FormValue("runtime"), c.FormValue("model"), c.FormValue("action"), map[string]any{"accept_license": c.FormValue("accept_license") == "true"})
		if err != nil {
			return echo.NewHTTPError(400, err.Error())
		}
		return c.Redirect(303, "/admin/settings#settings-models")
	}, guard)
	e.GET("/api/models/operations", func(c echo.Context) error {
		ctx := c.Request().Context()
		if c.QueryParam("render") != "1" {
			rows, err := dbc.Queries(ctx).ListModelOperations(ctx)
			if err != nil {
				return err
			}
			return c.JSON(200, rows)
		}
		sse := datastar.NewSSE(c.Response(), c.Request())
		for ctx.Err() == nil {
			id, _, err := common.RequireSessionUser(c, sm)
			if err != nil {
				return nil
			}
			if runtimecfg.RequireAdmin(ctx, dbc, id) != nil {
				return nil
			}
			rows, err := dbc.Queries(ctx).ListModelOperations(ctx)
			if err != nil {
				return err
			}
			inventory, err := modelruntime.Request(ctx, "/v1/models", nil)
			message := ""
			if err != nil {
				message = fmt.Sprint(err)
			}
			if values, readErr := runtimecfg.Read(ctx, dbc); readErr == nil {
				var data map[string]any
				if json.Unmarshal(inventory, &data) == nil && data != nil {
					data["assignments"] = values
					inventory, _ = json.Marshal(data)
				}
			}
			if err := sse.PatchElementTempl(templates.ModelInventory(inventory, rows, message)); err != nil {
				return nil
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(5 * time.Second):
			}
		}
		return nil
	}, guard)
}

func snapshotString(v any) string {
	s, _ := v.(string)
	return s
}

func validateAssignment(raw []byte, key, model string) error {
	for _, row := range modelruntime.InventoryRows(raw) {
		if row.Name != model {
			continue
		}
		for _, assignment := range row.Assignments {
			if assignment.Key == key {
				return nil
			}
		}
	}
	return fmt.Errorf("model must be installed and support this task before assignment")
}
