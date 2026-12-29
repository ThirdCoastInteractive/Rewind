package common

import (
	"encoding/json"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
)

// StudioActionRedirect keeps native form fallback while navigating an SSE client
// to the newly created creative resource through the application's page boundary.
func StudioActionRedirect(c echo.Context, status int, destination string) error {
	if c.Request().Header.Get("X-Rewind-Studio-Action") != "true" {
		return c.Redirect(status, destination)
	}
	href, err := json.Marshal(destination)
	if err != nil {
		return err
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).ExecuteScript("window.RewindNavigation.navigate(" + string(href) + ")")
}
