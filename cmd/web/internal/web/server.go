package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	echootel "github.com/labstack/echo-otel/v4"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	ygowebsocket "github.com/reearth/ygo/provider/websocket"
	"go.opentelemetry.io/otel"
	oteltrace "go.opentelemetry.io/otel/trace"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"

	"thirdcoast.systems/rewind/cmd/web/handlers/api/channel_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/clip_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/creator_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/discard_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/fileserver"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/home_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/job_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/marker_api"
	settingsapi "thirdcoast.systems/rewind/cmd/web/handlers/api/settings_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/shownote_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/tag_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/upload_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/video_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/vision_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/watch_api"

	"thirdcoast.systems/rewind/cmd/web/handlers/api/agent_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/runtime_api"
	"thirdcoast.systems/rewind/cmd/web/internal/producer"
	"thirdcoast.systems/rewind/cmd/web/internal/shownote"
	"thirdcoast.systems/rewind/cmd/web/internal/telemetry"
	staticpkg "thirdcoast.systems/rewind/cmd/web/internal/web/utils/static"
	"thirdcoast.systems/rewind/internal/agent"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	rewindmcp "thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	workspace "thirdcoast.systems/rewind/internal/shownote"
	"thirdcoast.systems/rewind/internal/turn"
	"thirdcoast.systems/rewind/pkg/encryption"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Webserver is the main HTTP server that wires together routing, middleware, and all handler groups.
type Webserver struct {
	*echo.Echo
	sessionManager      *auth.SessionManager
	encryptionManager   *encryption.Manager
	dbc                 *db.DatabaseConnection
	staticCache         *staticpkg.StaticCache
	fileServer          *fileserver.FileServer
	settingsCache       *db.SettingsCache
	telemetryHub        *telemetry.Hub
	sceneHub            *producer.SceneHub
	showNoteHub         *shownote.Hub
	showNoteCollab      *ygowebsocket.Server
	collaborationAccess collaborationAccess
	allowedExtensionIDs map[string]struct{}
	turnProvider        *turn.Provider
}

// Shutdown drains persisted collaboration updates before closing HTTP peers.
func (s *Webserver) Shutdown(ctx context.Context) error {
	return errors.Join(s.showNoteCollab.Shutdown(ctx), s.Echo.Shutdown(ctx))
}

// NewWebserver initializes the Echo server, registers all routes and middleware, and returns a ready-to-start Webserver.
func NewWebserver(ctx context.Context, dbc *db.DatabaseConnection, encryptionManager *encryption.Manager, sessionManager *auth.SessionManager, providers ...*turn.Provider) (*Webserver, error) {
	if err := runtimecfg.Start(ctx, dbc, "web"); err != nil {
		return nil, err
	}
	e := echo.New()
	if plugin.LiveIngest() != nil {
		e.Pre(redirectPublicAliases)
		slog.Info("built-in assistant disabled; connect an external assistant from Settings")
	} else {
		agent_api.Register(e, sessionManager, dbc)
		if agentWorkersEnabled() {
			agent.Start(ctx, dbc)
		} else {
			slog.Info("built-in agent workers disabled by REWIND_DISABLE_AGENT_WORKER")
		}
	}
	runtime_api.Register(e, sessionManager, dbc)
	events.Default.Start(ctx, dbc)
	vision_api.Register(e, sessionManager, dbc)

	// Initialize static cache
	staticCache, err := staticpkg.NewStaticCache()
	if err != nil {
		return nil, err
	}

	// Initialize settings cache
	settingsCache, err := db.NewSettingsCache(ctx, dbc)
	if err != nil {
		return nil, err
	}
	report := workspace.WorkspacePreflight(ctx, dbc)
	if !report.CanEnable {
		return nil, fmt.Errorf("show-note workspace preflight failed: %d pending, %d failed", report.Pending, report.Failed)
	}

	collab := ygowebsocket.NewServerWithPersistence(workspace.NewPostgresPersistence(dbc))
	collab.PersistCoalesceWindow = -1
	go shownote_api.RunMaterializations(ctx, dbc, collab)
	collab.MaxPeersPerRoom = 32
	collab.MaxConnections = 512
	collab.MaxMessageBytes = 8 << 20
	collab.MaxUpdateBytes = 8 << 20
	collab.MaxAwarenessClientsPerRoom = 32
	collab.MaxAwarenessBytesPerRoom = 1 << 20
	collab.AwarenessExpiry = 45 * time.Second
	collab.Authorize = func(r *http.Request) (ygowebsocket.ConnectionConfig, bool) {
		if r.Context().Err() != nil {
			return ygowebsocket.ConnectionConfig{}, false
		}
		userID, _, err := sessionManager.GetSession(r)
		if err != nil {
			return ygowebsocket.ConnectionConfig{}, false
		}
		var userUUID, noteUUID pgtype.UUID
		if err := userUUID.Scan(userID); err != nil {
			return ygowebsocket.ConnectionConfig{}, false
		}
		if err := noteUUID.Scan(path.Base(r.URL.Path)); err != nil {
			return ygowebsocket.ConnectionConfig{}, false
		}
		access := workspace.UserAccess(r.Context(), dbc, noteUUID, userUUID)
		if access.Allowed {
			if err := workspace.EnsureWorkspaceDocument(r.Context(), dbc, noteUUID); err != nil {
				slog.Error("show-note workspace migration failed", "show_note_id", noteUUID.String(), "error", err)
				return ygowebsocket.ConnectionConfig{}, false
			}
		}
		return ygowebsocket.ConnectionConfig{ReadOnly: access.ReadOnly}, access.Allowed
	}

	webserver := &Webserver{
		Echo:                e,
		sessionManager:      sessionManager,
		encryptionManager:   encryptionManager,
		dbc:                 dbc,
		staticCache:         staticCache,
		fileServer:          fileserver.NewFileServer(),
		settingsCache:       settingsCache,
		telemetryHub:        telemetry.NewHub(),
		sceneHub:            producer.NewSceneHub(),
		showNoteHub:         shownote.NewHub(),
		showNoteCollab:      collab,
		allowedExtensionIDs: parseCommaSeparatedSet(os.Getenv("EXTENSION_ALLOWED_CLIENT_IDS")),
	}
	if len(providers) > 0 {
		webserver.turnProvider = providers[0]
	}
	shownote.StartRoomEventNotifications(ctx, dbc, webserver.showNoteHub)

	if len(webserver.allowedExtensionIDs) == 0 {
		slog.Info("EXTENSION_ALLOWED_CLIENT_IDS not set; extension CORS will be allowed only on localhost/private IP")
	}

	webserver.registerRoutes(rewindmcp.Handler(ctx, dbc, encryptionManager))
	webserver.setupMiddleware()

	return webserver, nil
}

func agentWorkersEnabled() bool {
	raw := strings.TrimSpace(os.Getenv("REWIND_DISABLE_AGENT_WORKER"))
	if raw == "" {
		return true
	}
	disabled, err := strconv.ParseBool(raw)
	if err != nil {
		slog.Warn("invalid REWIND_DISABLE_AGENT_WORKER value; keeping workers enabled", "value", raw)
		return true
	}
	return !disabled
}

func parseCommaSeparatedSet(raw string) map[string]struct{} {
	set := map[string]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		v := strings.TrimSpace(part)
		if v == "" {
			continue
		}
		set[v] = struct{}{}
	}
	return set
}

// skipGzip leaves media and a few control routes identity-coded.
// Gzip on a multi-GB MP4 stalls the download (no Content-Length, CPU-bound).
// SSE is compressed. Handlers flush, and Echo's gzip writer emits the event
// before Close. Accept: text/event-stream does not override a skip below.
func skipGzip(c echo.Context) bool {
	if c.Request().Header.Get("Range") != "" {
		return true
	}
	p := c.Request().URL.Path
	switch {
	case p == "/mcp", p == "/api/ml/jobs/clear", p == "/api/ml/jobs/pause":
		return true
	case strings.Contains(p, "/download"):
		return true
	case mediaFileStream(p):
		return true
	case strings.HasPrefix(p, "/extension/"), strings.HasPrefix(p, "/admin/debug/pprof"):
		return true
	default:
		return false
	}
}

// mediaFileStream is a video file (/videos/.../stream, /videos/.../streams/...)
// or a stitch file (/stitch/.../stream). Other /stream routes are SSE and flush:
// /exports/stream, /api/jobs/stream, /api/jobs/.../logs/stream,
// /api/clip-exports/.../stream, /api/show-notes/.../producer/stream,
// /api/show-notes/.../scene/stream, and /api/extension/status/stream.
func mediaFileStream(p string) bool {
	if strings.Contains(p, "/videos/") && (strings.HasSuffix(p, "/stream") || strings.Contains(p, "/streams/")) {
		return true
	}
	return strings.Contains(p, "/stitch/") && strings.HasSuffix(p, "/stream")
}

func gzipMiddleware() echo.MiddlewareFunc {
	return middleware.GzipWithConfig(middleware.GzipConfig{
		Level:   5,
		Skipper: skipGzip,
	})
}

// securityHeaders adds standard security and privacy headers to every response.
func securityHeaders(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		h := c.Response().Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=(self), microphone=(self), geolocation=()")
		return next(c)
	}
}

func (s *Webserver) setupMiddleware() {
	s.HideBanner = true
	s.HidePort = true
	observability.InstrumentHTTPConnections(s.Server)
	s.Use(middleware.BodyLimitWithConfig(middleware.BodyLimitConfig{
		Limit: "2M",
		Skipper: func(c echo.Context) bool {
			switch c.Path() {
			case "/api/upload", "/api/tus/:id":
				return true
			default:
				return false
			}
		},
	}))
	s.Use(middleware.Recover())
	s.Use(middleware.RequestID())
	s.Use(echootel.NewMiddlewareWithConfig(echootel.Config{
		ServerName:     "rewind",
		TracerProvider: otel.GetTracerProvider(),
		MeterProvider:  otel.GetMeterProvider(),
		Propagators:    otel.GetTextMapPropagator(),
	}))
	s.Use(liveStreamTransport)
	s.Use(gzipMiddleware())
	s.Use(securityHeaders)
	s.Use(pageNavigation)
	s.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		Skipper: func(c echo.Context) bool {
			switch c.Path() {
			case "/mcp",
				"/api/player-sessions/:code/player/telemetry",
				"/api/player-sessions/:code/player/stream",
				"/api/player-sessions/:code/producer/stream",
				"/api/show-notes/:id/events",
				"/api/show-notes/:id/signal",
				"/api/show-notes/:id/producer/stream",
				"/api/show-notes/:id/scene/stream",
				"/api/show-notes/:id/telemetry",
				"/api/tus/:id":
				return true
			default:
				return false
			}
		},
		LogURI:       true,
		LogMethod:    true,
		LogStatus:    true,
		LogLatency:   true,
		LogRemoteIP:  true,
		LogRequestID: true,
		LogError:     true,
		HandleError:  false,
		LogValuesFunc: func(c echo.Context, v middleware.RequestLoggerValues) error {
			fields := []any{
				"method", v.Method,
				"uri", v.URI,
				"status", v.Status,
				"latency", v.Latency,
				"remote_ip", v.RemoteIP,
				"request_id", v.RequestID,
			}
			if spanContext := oteltrace.SpanContextFromContext(c.Request().Context()); spanContext.IsValid() {
				fields = append(fields, "trace_id", spanContext.TraceID().String(), "span_id", spanContext.SpanID().String())
			}
			if v.Error != nil {
				fields = append(fields, "error", v.Error)
			}
			slog.Info("request", fields...)
			return nil
		},
	}))

	// Middleware to set access level and registration setting in context
	s.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			// Read access level directly from the session cookie (stored at login)
			accessLevel := s.sessionManager.GetAccessLevel(c.Request())

			// For authenticated users, validate the session against the DB.
			// This catches disabled users and sessions created before a
			// role change (sessions_invalidated_at).
			if accessLevel != auth.AccessUnauthenticated {
				userID, _, _ := s.sessionManager.GetSession(c.Request())
				var uid pgtype.UUID
				if err := uid.Scan(userID); err == nil {
					q := s.dbc.Queries(c.Request().Context())
					row, err := q.GetSessionInvalidation(c.Request().Context(), uid)
					if err != nil {
						if errors.Is(err, pgx.ErrNoRows) {
							slog.Info("missing user session cleared", "user_id", userID)
							s.sessionManager.ClearSession(c.Response().Writer, c.Request())
							accessLevel = auth.AccessUnauthenticated
						} else {
							// Transient DB errors (pool exhaustion, network) must not log the user out.
							slog.Warn("session invalidation check failed", "user_id", userID, "error", err)
						}
					} else if !row.Enabled {
						// User is disabled - clear session
						slog.Info("disabled user session cleared", "user_id", userID)
						s.sessionManager.ClearSession(c.Response().Writer, c.Request())
						accessLevel = auth.AccessUnauthenticated
					} else if row.SessionsInvalidatedAt.Valid {
						createdAt := s.sessionManager.GetSessionCreatedAt(c.Request())
						if !createdAt.IsZero() && row.SessionsInvalidatedAt.Time.After(createdAt) {
							slog.Info("invalidated session cleared", "user_id", userID)
							s.sessionManager.ClearSession(c.Response().Writer, c.Request())
							accessLevel = auth.AccessUnauthenticated
						}
					}
				}
			}

			// Set in Echo context for handlers (stored as plain string for cross-package compatibility)
			c.Set("accessLevel", string(accessLevel))

			// Read registration setting from cache (no DB round-trip)
			regEnabled := s.settingsCache.Get().RegistrationEnabled

			// Set both values in request context for templates
			ctx := context.WithValue(c.Request().Context(), ctxkeys.AccessLevel, string(accessLevel))
			ctx = context.WithValue(ctx, ctxkeys.RegistrationEnabled, regEnabled)
			ctx = context.WithValue(ctx, ctxkeys.StaticVersion, s.staticCache.DistVersion())
			ctx = context.WithValue(ctx, ctxkeys.LiveProduct, plugin.LiveIngest() != nil)
			if authn := plugin.Auth(); authn != nil {
				if actor, err := authn.Current(c.Request()); err == nil && actor != nil {
					ctx = plugin.WithTenantScope(ctx, actor.TenantID, plugin.LiveIngest() != nil)
				} else {
					ctx = plugin.WithTenantScope(ctx, "", plugin.LiveIngest() != nil)
				}
			} else {
				ctx = plugin.WithTenantScope(ctx, "", plugin.LiveIngest() != nil)
			}
			appearanceTheme, appearanceMode := "", ""
			if accessLevel != auth.AccessUnauthenticated {
				userID, _, _ := s.sessionManager.GetSession(c.Request())
				var uid pgtype.UUID
				if uid.Scan(userID) == nil {
					if raw, err := s.dbc.Queries(ctx).GetInterfacePreferences(ctx, uid); err == nil {
						var prefs map[string]any
						if json.Unmarshal(raw, &prefs) == nil {
							ctx = context.WithValue(ctx, ctxkeys.InterfacePreferences, prefs)
							if value, ok := prefs["theme"].(string); ok {
								appearanceTheme = value
							}
							if value, ok := prefs["color_mode"].(string); ok {
								appearanceMode = value
							}
						}
					}
				}
			}
			ctx = plugin.WithAppearance(ctx, appearanceTheme, appearanceMode)
			c.SetRequest(c.Request().WithContext(ctx))

			return next(c)
		}
	})
}

// The MCP handler starts a database listener. Construct it at startup so
// registering and inspecting the HTTP routes does not start any workers.
func (s *Webserver) registerRoutes(mcp http.Handler) {
	if plugin.LiveIngest() == nil {
		s.registerEditorialRoutes()
		s.registerModelWorkspace()
	}
	exportsDir := poster.ExportsDir()
	adminGroup := s.registerAdminRoutes(exportsDir)
	apiGroup := s.Group("/api")
	s.registerLibraryAPI(apiGroup, adminGroup)
	s.registerShowNoteAPI(apiGroup)
	s.registerExtensionRoutes()
	s.registerSettingsRoutes()
	s.registerServiceRoutes(mcp)
	s.registerAuthRoutes()
	s.registerEditorRoutes(apiGroup, exportsDir)
	video_api.Register(apiGroup, s.sessionManager, s.dbc)
	content.RegisterCalendarAPI(apiGroup, s.sessionManager, s.dbc)
	content.RegisterTimelineAPI(apiGroup, s.sessionManager, s.dbc)
	s.registerPageRoutes(apiGroup)
}

func (s *Webserver) registerLibraryAPI(apiGroup, adminGroup *echo.Group) {
	discard_api.Register(apiGroup, s.sessionManager, s.dbc)
	apiGroup.GET("/home/stats", home_api.HandleStats(s.sessionManager, s.dbc))
	apiGroup.GET("/home/recent-published", home_api.HandleRecentPublished(s.sessionManager, s.dbc))
	apiGroup.GET("/home/recent-clips", home_api.HandleRecentClips(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/index", video_api.HandleIndex(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/catalog", video_api.HandleCatalog(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/uploaders", video_api.HandleUploaderOptions(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/recent", video_api.HandleRecent(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/stream", video_api.HandleStream(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/playback-events", video_api.HandlePlaybackEvent(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/save", video_api.HandleMembership(s.sessionManager, s.dbc, true))
	apiGroup.DELETE("/videos/:id/save", video_api.HandleMembership(s.sessionManager, s.dbc, false))
	apiGroup.GET("/videos/:id/streams/:filename", video_api.HandleStreamFile(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/thumbnail", video_api.HandleThumbnail(s.sessionManager, s.dbc, s.fileServer))
	apiGroup.GET("/videos/:id/preview.mp4", video_api.HandlePreview(s.sessionManager, s.dbc, s.fileServer))
	apiGroup.GET("/videos/:id/seek/seek.json", video_api.HandleSeekManifest(s.sessionManager, s.dbc, s.fileServer))
	apiGroup.GET("/videos/:id/seek/levels/:level/seek.vtt", video_api.HandleSeekVTT(s.sessionManager, s.dbc, s.fileServer))
	apiGroup.GET("/videos/:id/seek/levels/:level/:sheet", video_api.HandleSeekSheet(s.sessionManager, s.dbc, s.fileServer))
	apiGroup.GET("/videos/:id/waveform/waveform.json", video_api.HandleWaveformManifest(s.sessionManager, s.dbc, s.fileServer))
	apiGroup.GET("/videos/:id/waveform/peaks.i16", video_api.HandleWaveformPeaks(s.sessionManager, s.dbc, s.fileServer))
	apiGroup.GET("/videos/:id/captions.vtt", video_api.HandleCaptions(s.sessionManager, s.dbc, s.fileServer))
	apiGroup.GET("/videos/:id/censor-spans", video_api.HandleCensorSpans(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/download", video_api.HandleDownload(s.sessionManager, s.dbc, s.fileServer))
	apiGroup.GET("/videos/:id/markers", video_api.HandleMarkers(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/markers/render", video_api.HandleMarkersRender(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/comments/render", video_api.HandleCommentsRender(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/comments/fetch", video_api.HandleFetchVideoComments(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/tags/render", tag_api.HandleTagsRender(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/tags", tag_api.HandleAddTag(s.sessionManager, s.dbc))
	apiGroup.DELETE("/videos/:id/tags/:tagId", tag_api.HandleRemoveTag(s.sessionManager, s.dbc))
	apiGroup.GET("/tags", tag_api.HandleListTags(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/bulk-tag", tag_api.HandleBulkTag(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/delete-preview", video_api.HandleDeletePreview(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/delete", video_api.HandleDeleteVideos(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/transcript/render", video_api.HandleTranscriptRender(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/transcript/index", video_api.HandleTranscriptIndex(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/transcript/progress", video_api.HandleTranscriptProgress(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/audio-analysis", video_api.HandleAudioAnalysis(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/speaker-visibility", video_api.HandleAudioSpeakerVisibility(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/speaker-identity-wiki-options", video_api.HandleSpeakerIdentityWikiOptions(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/speaker-identity-dialog", video_api.HandleSpeakerIdentityDialog(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/speaker-identities", video_api.HandleSpeakerIdentitySave(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/speaker-identities/people", video_api.HandleSpeakerIdentityCreatePerson(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/speaker-identities/unlink", video_api.HandleSpeakerIdentityUnlink(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/voice-profile/enroll", video_api.HandleVoiceProfileEnroll(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/voice-profile/enabled", video_api.HandleVoiceProfileEnabled(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/voice-match", video_api.HandleVoiceMatchQueue(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/coverage", content.HandleVideoCoverage(s.sessionManager, s.dbc))
	video_api.RegisterSpeakerActions(apiGroup, s.sessionManager, s.dbc)
	video_api.RegisterWordRepair(adminGroup, apiGroup, s.sessionManager, s.dbc)
	apiGroup.GET("/videos/:id/context-windows", video_api.HandleContextWindowsList(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/context-windows", video_api.HandleContextWindowCreate(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/generation-retry", video_api.HandleGenerationRetry(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/context-windows/generate", video_api.HandleGenerateContextWindows(s.sessionManager, s.dbc))
	apiGroup.POST("/ml-jobs/:id/retry", video_api.HandleRetryMLJob(s.sessionManager, s.dbc))
	apiGroup.POST("/ml-jobs/:id/pause", video_api.HandlePauseMLJob(s.sessionManager, s.dbc))
	apiGroup.POST("/ml-jobs/:id/resume", video_api.HandleResumeMLJob(s.sessionManager, s.dbc))
	apiGroup.POST("/ml-jobs/:id/cancel", video_api.HandleCancelMLJob(s.sessionManager, s.dbc))
	apiGroup.POST("/ml-jobs/:id/priority", video_api.HandleSetMLJobPriority(s.sessionManager, s.dbc))
	apiGroup.GET("/ml/health", video_api.HandleMLRuntimeHealth(s.sessionManager, s.dbc))
	apiGroup.GET("/ml/jobs", video_api.HandleMLJobs(s.sessionManager, s.dbc))
	apiGroup.POST("/ml/jobs/pause", video_api.HandleSetMLPause(s.sessionManager, s.dbc))
	apiGroup.POST("/ml/jobs/clear", video_api.HandleClearMLQueue(s.sessionManager, s.dbc))
	apiGroup.POST("/ml/jobs/sweep", video_api.HandleSetMLSweep(s.sessionManager, s.dbc))
	apiGroup.POST("/ml/jobs/release", video_api.HandleReleaseParkedMLJobs(s.sessionManager, s.dbc))
	apiGroup.PUT("/context-windows/:id", video_api.HandleContextWindowUpdate(s.sessionManager, s.dbc))
	apiGroup.DELETE("/context-windows/:id", video_api.HandleContextWindowDelete(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/markers", video_api.HandleMarkersUpdate(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/clips", video_api.HandleClips(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/clips", video_api.HandleClipsCreate(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/redownload", video_api.HandleRedownload(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/download-format", video_api.HandleDownloadFormat(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/regenerate-assets", video_api.HandleRegenerateAssets(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/workflows", video_api.HandleVideoWorkflow(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/deadzone", video_api.HandleVideoDeadzone(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/jobs", video_api.HandleJobs(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:id/live", video_api.HandleVideoLive(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/position", settingsapi.HandleSavePlaybackPosition(s.sessionManager, s.dbc))
	apiGroup.POST("/videos/:id/source-layout/clear", video_api.HandleClearSourceLayout(s.sessionManager, s.dbc))
	video_api.RegisterVideoSuggestions(apiGroup, s.sessionManager, s.dbc)

	apiGroup.PUT("/markers/:id", marker_api.HandleCreateOrUpdate(s.sessionManager, s.dbc))
	apiGroup.DELETE("/markers/:id", marker_api.HandleDelete(s.sessionManager, s.dbc))

	apiGroup.PUT("/clips/:id", clip_api.HandleUpdate(s.sessionManager, s.dbc))
	apiGroup.POST("/clips/:id/copy", clip_api.HandleCopy(s.sessionManager, s.dbc))
	apiGroup.DELETE("/clips/:id", clip_api.HandleDelete(s.sessionManager, s.dbc))
	apiGroup.POST("/clips/:id/split", clip_api.HandleSplit(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:videoId/clips/:clipId/select", clip_api.HandleSelect(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:videoId/clips/:clipId/seek", clip_api.HandleSeek(s.sessionManager, s.dbc))
	apiGroup.POST("/clips/:clipId/crops", clip_api.HandleCropCreate(s.sessionManager, s.dbc))
	apiGroup.PUT("/clips/:clipId/crops/:cropId", clip_api.HandleCropUpdate(s.sessionManager, s.dbc))
	apiGroup.DELETE("/clips/:clipId/crops/:cropId", clip_api.HandleCropDelete(s.sessionManager, s.dbc))
	apiGroup.PUT("/clips/:clipId/shot-list", clip_api.HandleShotListUpdate(s.sessionManager, s.dbc))
	apiGroup.POST("/clips/:clipId/multicam-export", clip_api.HandleMulticamExport(s.sessionManager, s.dbc))
	apiGroup.POST("/clips/:id/exports", clip_api.HandleEnqueueExport(s.sessionManager, s.dbc))
	apiGroup.GET("/clip-exports/:id/stream", clip_api.HandleExportStatusStream(s.sessionManager, s.dbc))
	apiGroup.GET("/clip-exports/:id/download", clip_api.HandleDownloadExport(s.sessionManager, s.dbc))
	apiGroup.GET("/videos/:videoId/clips/export-status", clip_api.HandleBankExportStatus(s.sessionManager, s.dbc))

	// Cut page SSE endpoints
	apiGroup.POST("/videos/:id/cut/filter-cards", video_api.HandleFilterCards())

	apiGroup.POST("/upload", upload_api.HandleUpload(s.sessionManager, s.dbc), middleware.BodyLimit("10G"))
	upload_api.MountTus(s.Echo, s.sessionManager, s.dbc)
	apiGroup.POST("/download-jobs", job_api.HandleCreateDownload(s.sessionManager, s.dbc))
	apiGroup.POST("/jobs/:id/retry", job_api.HandleRetry(s.sessionManager, s.dbc))
	apiGroup.POST("/jobs/:id/cancel", job_api.HandleCancel(s.sessionManager, s.dbc))
	apiGroup.POST("/jobs/:id/finish", job_api.HandleFinish(s.sessionManager, s.dbc))
	apiGroup.POST("/jobs/:id/archive", job_api.HandleArchive(s.sessionManager, s.dbc))
	apiGroup.POST("/jobs/:id/unarchive", job_api.HandleUnarchive(s.sessionManager, s.dbc))
	apiGroup.POST("/jobs/archive", job_api.HandleArchiveBatch(s.sessionManager, s.dbc))
	apiGroup.GET("/jobs/index", job_api.HandleIndex(s.sessionManager, s.dbc))
	job_api.RegisterMLQueueActions(apiGroup, s.sessionManager, s.dbc)
	apiGroup.GET("/jobs/stream", job_api.HandleStream(s.sessionManager, s.dbc))
	apiGroup.GET("/jobs/:id/status", job_api.HandleStatus(s.sessionManager, s.dbc))
	apiGroup.GET("/jobs/:id/logs", job_api.HandleLogs(s.sessionManager, s.dbc))
	apiGroup.GET("/jobs/:id/logs/stream", job_api.HandleLogsStream(s.sessionManager, s.dbc))

	// Channel pages + channel watching (scheduled channel scans)
	apiGroup.GET("/channels/index", channel_api.HandleIndex(s.sessionManager, s.dbc))
	apiGroup.GET("/network/inspect", content.HandleNetworkInspect(s.sessionManager, s.dbc))
	apiGroup.GET("/network/context", content.HandleNetworkContext(s.sessionManager, s.dbc))
	apiGroup.POST("/network/group", content.HandleNetworkGroup(s.sessionManager, s.dbc))
	apiGroup.POST("/network/unlink", content.HandleNetworkUnlink(s.sessionManager, s.dbc))
	apiGroup.GET("/creators/channel-search", creator_api.HandleChannelSearch(s.sessionManager, s.dbc))
	apiGroup.GET("/creators/:id/channel-search", creator_api.HandleChannelSearch(s.sessionManager, s.dbc))
	apiGroup.GET("/creators/index", creator_api.HandleManagementIndex(s.sessionManager, s.dbc))
	apiGroup.POST("/creators/selection/preview", creator_api.HandleManagementPreview(s.sessionManager, s.dbc))
	apiGroup.POST("/creators/combine", creator_api.HandleManagementCombine(s.sessionManager, s.dbc))
	apiGroup.POST("/creators/rename", creator_api.HandleManagementRename(s.sessionManager, s.dbc))
	apiGroup.POST("/creators/separate", creator_api.HandleManagementSeparate(s.sessionManager, s.dbc))
	apiGroup.POST("/creators/dissolve-selected", creator_api.HandleManagementDissolve(s.sessionManager, s.dbc))
	apiGroup.POST("/creators/suggestions/dismiss", creator_api.HandleDismissExactSuggestion(s.sessionManager, s.dbc))
	apiGroup.POST("/creators/suggestions/merge", creator_api.HandleMergeExactSuggestion(s.sessionManager, s.dbc))
	apiGroup.POST("/watches", watch_api.HandleCreate(s.sessionManager, s.dbc))
	apiGroup.POST("/watches/:id", watch_api.HandleUpdate(s.sessionManager, s.dbc))
	apiGroup.POST("/watches/:id/toggle", watch_api.HandleToggle(s.sessionManager, s.dbc))
	apiGroup.POST("/watches/:id/scan", watch_api.HandleScanNow(s.sessionManager, s.dbc))
	apiGroup.POST("/watches/:id/delete", watch_api.HandleDelete(s.sessionManager, s.dbc))

	apiGroup.POST("/settings/keybindings", settingsapi.HandleKeybindingUpdate(s.sessionManager, s.dbc))
	apiGroup.DELETE("/settings/keybindings/:action", settingsapi.HandleKeybindingDelete(s.sessionManager, s.dbc))
	apiGroup.POST("/settings/keybindings/reset", settingsapi.HandleKeybindingReset(s.sessionManager, s.dbc))
}

func (s *Webserver) registerShowNoteAPI(apiGroup *echo.Group) {
	// Show Notes API (workspace/collab document, hosts, live session)
	apiGroup.GET("/show-notes/:id/document/:room", echo.WrapHandler(s.collaborationAccess.wrap(s.showNoteCollab)))
	apiGroup.GET("/show-notes/:id/workspace", shownote_api.HandleWorkspaceState(s.sessionManager, s.dbc))
	apiGroup.GET("/show-notes/:id/events", shownote_api.HandleRoomEventStream(s.sessionManager, s.dbc, s.showNoteHub))
	apiGroup.POST("/show-notes/:id/messages", shownote_api.HandlePostRoomMessage(s.sessionManager, s.dbc))
	apiGroup.POST("/show-notes/:id/reviews", shownote_api.HandleCreateReview(s.sessionManager, s.dbc, s.showNoteCollab))
	apiGroup.POST("/show-notes/:id/reviews/:threadId/replies", shownote_api.HandlePostReviewReply(s.sessionManager, s.dbc))
	apiGroup.PUT("/show-notes/:id/reviews/:threadId/status", shownote_api.HandleReviewStatus(s.sessionManager, s.dbc, s.showNoteCollab))
	apiGroup.POST("/show-notes/:id/references/:referenceId/materialize", shownote_api.HandleMaterializeReference(s.sessionManager, s.dbc, s.showNoteCollab))
	apiGroup.GET("/show-notes/:id/signal", shownote_api.HandleSignalProxy(s.sessionManager, s.dbc)) // WebRTC signaling -> SFU
	apiGroup.GET("/show-notes/:id/ice", shownote_api.HandleICEConfig(s.sessionManager, s.dbc, s.turnProvider))
	apiGroup.POST("/show-notes/:id/hosts", s.collaborationAccess.changingHosts(shownote_api.HandleAddHost(s.sessionManager, s.dbc)))
	apiGroup.DELETE("/show-notes/:id/hosts/:userId", s.collaborationAccess.changingHosts(shownote_api.HandleRemoveHost(s.sessionManager, s.dbc)))
	apiGroup.PUT("/show-notes/:id", shownote_api.HandleUpdateShowNote(s.sessionManager, s.dbc))
	apiGroup.DELETE("/show-notes/:id", shownote_api.HandleDeleteShowNote(s.sessionManager, s.dbc))

	// Show Notes live session (producer v2: the show note IS the session)
	apiGroup.POST("/show-notes/:id/live", shownote_api.HandleGoLive(s.sessionManager, s.dbc, s.sceneHub))
	apiGroup.POST("/show-notes/:id/offline", shownote_api.HandleEndLive(s.sessionManager, s.dbc))
	apiGroup.POST("/show-notes/:id/scene/apply", shownote_api.HandleApplyScene(s.sessionManager, s.dbc, s.sceneHub))
	apiGroup.POST("/show-notes/:id/scene/set", shownote_api.HandleSetScene(s.sessionManager, s.dbc, s.sceneHub))
	apiGroup.GET("/show-notes/:id/scene/presets/render", shownote_api.HandleScenePresetsRender(s.sessionManager, s.dbc))
	apiGroup.POST("/show-notes/:id/scene/presets", shownote_api.HandleSaveScenePreset(s.sessionManager, s.dbc))
	apiGroup.POST("/show-notes/:id/scene/presets/:presetId/apply", shownote_api.HandleApplyScenePreset(s.sessionManager, s.dbc, s.sceneHub))
	apiGroup.DELETE("/show-notes/:id/scene/presets/:presetId", shownote_api.HandleDeleteScenePreset(s.sessionManager, s.dbc))
	apiGroup.GET("/show-notes/:id/content-sources", shownote_api.HandleContentSourcesRender(s.sessionManager, s.dbc))
	apiGroup.GET("/show-notes/:id/content/:videoId", shownote_api.HandleContentStream(s.dbc))
	apiGroup.POST("/show-notes/:id/director", shownote_api.HandleTakeDirector(s.sessionManager, s.dbc))
	apiGroup.GET("/show-notes/:id/producer/stream", shownote_api.HandleLiveProducerStream(s.sessionManager, s.dbc, s.telemetryHub))
	apiGroup.GET("/show-notes/:id/scene/stream", shownote_api.HandleLiveSceneStream(s.sessionManager, s.dbc, s.telemetryHub, s.sceneHub))
	apiGroup.POST("/show-notes/:id/telemetry", shownote_api.HandleLiveTelemetryPost(s.telemetryHub))
}

func (s *Webserver) registerServiceRoutes(mcp http.Handler) {
	// MCP Streamable HTTP — bearer API tokens, not session cookies.
	s.Any("/mcp", echo.WrapHandler(mcp))

	// Health check
	s.GET("/healthz", func(c echo.Context) error {
		return c.String(200, "ok")
	})

	// Static file serving
	s.GET("/static/*", s.staticCache.ServeStaticFile("/static/"))

	// Favicon — serve a minimal transparent 1x1 ICO to prevent 404s on every page load.
	s.GET("/favicon.ico", func(c echo.Context) error {
		c.Response().Header().Set(echo.HeaderCacheControl, "public, max-age=86400")
		// 1x1 transparent ICO (70 bytes)
		ico := []byte{
			0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x01, 0x01,
			0x00, 0x00, 0x01, 0x00, 0x18, 0x00, 0x30, 0x00,
			0x00, 0x00, 0x16, 0x00, 0x00, 0x00, 0x28, 0x00,
			0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x02, 0x00,
			0x00, 0x00, 0x01, 0x00, 0x18, 0x00, 0x00, 0x00,
			0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00,
			0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
			0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
			0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		}
		return c.Blob(http.StatusOK, "image/x-icon", ico)
	})
}
