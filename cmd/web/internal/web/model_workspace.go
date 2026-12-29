package web

import (
	"github.com/labstack/echo/v4"
	"net/http"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
)

func (s *Webserver) registerModelWorkspace() {
	s.GET("/models", func(c echo.Context) error {
		_, name, err := common.RequireSessionUser(c, s.sessionManager)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		c.Response().Header().Set("Cache-Control", "no-store")
		c.Response().Header().Set("Content-Type", "text/html; charset=utf-8")
		return templates.ModelWorkspace(name).Render(c.Request().Context(), c.Response())
	})
}
