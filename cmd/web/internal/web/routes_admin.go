package web

import (
	"net"
	"net/http"
	"net/http/pprof"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/admin"
)

const adminPrefix = "/admin"

// Return the protected group so handlers shared with /api inherit the same guard.
func (s *Webserver) registerAdminRoutes(exportsDir string) *echo.Group {
	adminGroup := s.Group(adminPrefix)
	adminGroup.Use(s.requireAdmin)

	adminGroup.GET("", admin.HandleAdminHomePage(s.sessionManager, s.dbc))
	adminGroup.GET("/processing", admin.HandleProcessingPage(s.sessionManager))
	adminGroup.GET("/processing/coverage", admin.HandleProcessingCoverage(s.sessionManager, s.dbc))
	adminGroup.GET("/processing/live", admin.HandleProcessingLive(s.sessionManager, s.dbc))
	adminGroup.GET("/transcription-backfill", admin.HandleTranscriptionBackfillPage(s.sessionManager))
	adminGroup.POST("/transcription-backfill/queue", admin.HandleTranscriptionBackfill(s.sessionManager, s.dbc))
	adminGroup.GET("/settings", admin.HandleAdminSettingsPage(s.sessionManager, s.dbc, s.encryptionManager, exportsDir))
	adminGroup.POST("/settings", admin.HandleAdminSettings(s.sessionManager, s.dbc, s.settingsCache))
	adminGroup.POST("/settings/clipart", admin.HandleAdminClipart(s.sessionManager, s.dbc, s.encryptionManager, exportsDir))
	admin.RegisterCensorLexicon(adminGroup, s.sessionManager, s.dbc)
	adminGroup.GET("/users", admin.HandleAdminUsersPage(s.sessionManager, s.dbc))
	adminGroup.POST("/users/:id/enable", admin.HandleAdminUserEnable(s.sessionManager, s.dbc))
	adminGroup.POST("/users/:id/role", admin.HandleAdminUserRole(s.sessionManager, s.dbc))
	adminGroup.POST("/refresh-assets", admin.HandleAdminRefreshAssets(s.sessionManager, s.dbc))
	adminGroup.GET("/library", admin.HandleAdminLibraryPage(s.sessionManager, s.dbc))
	adminGroup.GET("/storage", admin.HandleAdminStoragePage(s.sessionManager, s.dbc))
	adminGroup.GET("/storage/orphan-media", admin.HandleOrphanMedia(s.sessionManager, s.dbc))
	adminGroup.POST("/storage/orphan-media", admin.HandleOrphanMediaAction(s.sessionManager, s.dbc))
	adminGroup.POST("/storage/channels/:id/protect", admin.HandleAdminStorageProtect(s.sessionManager, s.dbc))
	// Asset health
	adminGroup.GET("/asset-health", admin.HandleAdminAssetHealthPage(s.sessionManager, s.dbc))
	adminGroup.POST("/asset-health/:id/retry", admin.HandleAdminAssetHealthRetry(s.sessionManager, s.dbc))
	adminGroup.POST("/asset-health/retry-all", admin.HandleAdminAssetHealthRetryAll(s.sessionManager, s.dbc))
	adminGroup.GET("/database", admin.HandleAdminDatabasePage(s.sessionManager, s.dbc))
	adminGroup.POST("/database/reset-statements", admin.HandleAdminDatabaseResetStatements(s.sessionManager, s.dbc))
	registerAdminPprof(adminGroup)
	// Exports management
	adminGroup.GET("/exports", admin.HandleAdminExportsPage(s.sessionManager, s.dbc))
	adminGroup.GET("/exports/index", admin.HandleAdminExportsIndex(s.sessionManager, s.dbc))
	adminGroup.POST("/exports/delete-all", admin.HandleAdminExportsDeleteAll(s.sessionManager, s.dbc))
	adminGroup.POST("/exports/delete/:status", admin.HandleAdminExportsDeleteByStatus(s.sessionManager, s.dbc))
	adminGroup.POST("/exports/requeue-errors", admin.HandleAdminExportsRequeueErrors(s.sessionManager, s.dbc))
	adminGroup.POST("/exports/:id/requeue", admin.HandleAdminExportRequeue(s.sessionManager, s.dbc))
	adminGroup.DELETE("/exports/:id", admin.HandleAdminExportDelete(s.sessionManager, s.dbc))
	// Webhooks.
	adminGroup.GET("/webhooks", admin.HandleAdminWebhooksPage(s.sessionManager, s.dbc))
	adminGroup.POST("/webhooks", admin.HandleAdminWebhookCreate(s.sessionManager, s.dbc, s.encryptionManager))
	adminGroup.POST("/webhooks/:id", admin.HandleAdminWebhookUpdate(s.sessionManager, s.dbc, s.encryptionManager))
	adminGroup.POST("/webhooks/:id/rotate", admin.HandleAdminWebhookRotate(s.sessionManager, s.dbc))
	adminGroup.POST("/webhooks/:id/delete", admin.HandleAdminWebhookDelete(s.sessionManager, s.dbc))
	adminGroup.POST("/webhooks/:id/test", admin.HandleAdminWebhookTest(s.sessionManager, s.dbc, s.encryptionManager))
	adminGroup.POST("/webhooks/:id/deliveries/:delivery/redeliver", admin.HandleAdminWebhookRedeliver(s.sessionManager, s.dbc))
	// YouTube account setup and OAuth callback.
	adminGroup.GET("/youtube", admin.HandleAdminYouTubePage(s.sessionManager, s.dbc))
	adminGroup.POST("/youtube", admin.HandleAdminYouTubeSave(s.sessionManager, s.dbc))
	adminGroup.GET("/youtube/callback", admin.HandleAdminYouTubeCallback(s.sessionManager, s.dbc))
	adminGroup.GET("/youtube/:id/connect", admin.HandleAdminYouTubeConnect(s.sessionManager, s.dbc))
	adminGroup.POST("/youtube/:id/deactivate", admin.HandleAdminYouTubeDeactivate(s.sessionManager, s.dbc))
	adminGroup.POST("/youtube/visibility", admin.HandleAdminYouTubeVisibility(s.dbc))
	adminGroup.POST("/youtube/playlist", admin.HandleAdminYouTubePlaylistAdd(s.dbc))
	adminGroup.POST("/youtube/publish", admin.HandleAdminYouTubePublish(s.dbc))
	adminGroup.GET("/youtube/studio", admin.HandleAdminYouTubeStudioEdit())
	admin.RegisterYouTubePanel(adminGroup, s.sessionManager, s.dbc)
	return adminGroup
}

func (s *Webserver) requireAdmin(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, username, err := s.sessionManager.GetSession(c.Request())
		if err != nil {
			return c.Redirect(302, "/login")
		}

		// Access level is stored in the session cookie at login time.
		if s.sessionManager.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "forbidden")
		}

		var userUUID pgtype.UUID
		if err := userUUID.Scan(userID); err != nil {
			return c.String(500, "invalid session")
		}

		c.Set("currentUserUUID", userUUID)
		c.Set("currentUsername", username)
		return next(c)
	}
}

func registerAdminPprof(g *echo.Group) {
	const subpath = "/debug/pprof"
	pprofGroup := g.Group(subpath)
	pprofGroup.Use(pprofMiddleware(adminPrefix + subpath))
	pprofGroup.GET("", pprofNoop)
	pprofGroup.GET("/*", pprofNoop)
	pprofGroup.POST("/symbol", pprofNoop)
}

func pprofNoop(echo.Context) error { return nil }

func pprofMiddleware(prefix string) echo.MiddlewareFunc {
	prefix = strings.TrimRight(prefix, "/")
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if !pprofLocalRequest(c) {
				return c.String(http.StatusForbidden, "pprof is only available from localhost")
			}
			req := c.Request()
			reqPath := req.URL.Path
			switch {
			case strings.HasPrefix(reqPath, prefix+"/cmdline"):
				pprof.Cmdline(c.Response(), req)
			case strings.HasPrefix(reqPath, prefix+"/profile"):
				pprof.Profile(c.Response(), req)
			case strings.HasPrefix(reqPath, prefix+"/symbol"):
				pprof.Symbol(c.Response(), req)
			case strings.HasPrefix(reqPath, prefix+"/trace"):
				pprof.Trace(c.Response(), req)
			default:
				name := strings.TrimPrefix(reqPath, prefix)
				name = strings.TrimPrefix(name, "/")
				if name != "" {
					pprof.Handler(name).ServeHTTP(c.Response(), req)
				} else {
					pprof.Index(c.Response(), req)
				}
			}
			return nil
		}
	}
}

func pprofLocalRequest(c echo.Context) bool {
	if isLoopbackHost(hostWithoutPort(c.Request().Host)) {
		return true
	}
	if isLoopbackHost(c.RealIP()) {
		return true
	}
	if xff := c.Request().Header.Get(echo.HeaderXForwardedFor); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if isLoopbackHost(hostWithoutPort(first)) {
			return true
		}
	}
	if xri := c.Request().Header.Get(echo.HeaderXRealIP); xri != "" && isLoopbackHost(hostWithoutPort(xri)) {
		return true
	}
	return false
}

func hostWithoutPort(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return host
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

func isLoopbackHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
