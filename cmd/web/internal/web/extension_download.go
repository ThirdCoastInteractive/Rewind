package web

import (
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/internal/extensionpack"
)

func (s *Webserver) HandleExtensionChrome(c echo.Context) error {
	return serveExtensionArchive(c, "rewind-chrome.zip", extensionpack.ChromeArchive)
}

func (s *Webserver) HandleExtensionFirefox(c echo.Context) error {
	return serveExtensionArchive(c, "rewind-firefox.xpi", extensionpack.FirefoxArchive)
}

func serveExtensionArchive(c echo.Context, filename string, build func() ([]byte, error)) error {
	body, err := build()
	if err != nil {
		slog.Error("failed to build browser extension archive", "filename", filename, "error", err)
		return c.String(http.StatusInternalServerError, "Could not build the extension")
	}
	c.Response().Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	c.Response().Header().Set("Cache-Control", "no-cache")
	return c.Blob(http.StatusOK, "application/zip", body)
}
