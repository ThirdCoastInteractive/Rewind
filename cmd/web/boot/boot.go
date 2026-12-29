// Package boot starts the HTTP server. It lives under cmd/web so it can import
// cmd/web/internal/web, and is importable from pkg/rewindapp.
package boot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"log/slog"

	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/cmd/web/internal/web"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/internal/encode"
	"thirdcoast.systems/rewind/internal/mcp"
	"thirdcoast.systems/rewind/internal/schedule"
	"thirdcoast.systems/rewind/internal/setup"
	"thirdcoast.systems/rewind/internal/turn"
	"thirdcoast.systems/rewind/internal/webhooks"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

// StartWeb serves the Rewind UI. Plugins must already be Use'd, or Defaults fill gaps.
func StartWeb(ctx context.Context, dbc *db.DatabaseConnection, conf *config.Config, providers ...*turn.Provider) error {
	if err := application.ValidateProcessSecrets(); err != nil {
		return fmt.Errorf("refusing to start: %w", err)
	}
	encMgr, err := application.InitEncryptionManager()
	if err != nil {
		return fmt.Errorf("initialize encryption manager: %w", err)
	}

	sessionMgr := auth.NewSessionManager(os.Getenv("SESSION_SECRET"))
	if plugin.Auth() == nil {
		plugin.Use(plugin.Set{Authn: auth.NewLocalAuth(sessionMgr)})
	}
	builtin.Defaults(dbc)
	if plugin.Auth() == nil || plugin.Blobs() == nil {
		return fmt.Errorf("plugin auth and blob are required")
	}
	if err := setup.Prepare(ctx, dbc); err != nil {
		return fmt.Errorf("prepare setup token: %w", err)
	}

	e, err := web.NewWebserver(ctx, dbc, encMgr, sessionMgr, providers...)
	if err != nil {
		return fmt.Errorf("create webserver: %w", err)
	}
	if live := plugin.LiveIngest(); live != nil {
		live.Mount(e.Echo)
	}
	if a := plugin.Auth(); a != nil {
		a.Mount(e.Echo)
	}

	port := conf.WebServerPort
	if port == 0 {
		port = 8080
	}
	addr := ":" + strconv.Itoa(port)

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = e.Shutdown(shutdownCtx)
	}()

	go webhooks.Run(ctx, dbc, encMgr)
	if plugin.LiveIngest() == nil {
		go mcp.RunEditorialPreviews(ctx, dbc)
		go editorial.RunModelBenchmarks(ctx, dbc)
	}
	go runTimelineBuilds(ctx, dbc)
	go content.WarmReviewTimings(ctx, dbc)
	go encode.WarmQueuedExportTimings(ctx, dbc)

	slog.Info("Listening", "addr", addr)
	if err := e.Start(addr); err != nil {
		if errors.Is(err, http.ErrServerClosed) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return nil
		}
		return err
	}
	return nil
}

func runTimelineBuilds(ctx context.Context, dbc *db.DatabaseConnection) {
	run := func() {
		if err := schedule.EnsureTimelineBuilds(ctx, dbc, time.Now()); err != nil {
			slog.Error("timeline series builds", "error", err)
		}
		if err := schedule.EnsureApprovedExports(ctx, dbc, time.Now()); err != nil {
			slog.Error("approved exports", "error", err)
		}
		if err := schedule.PublishApproved(ctx, dbc); err != nil {
			slog.Error("approved publish", "error", err)
		}
	}
	run()
	tick := time.NewTicker(15 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			run()
		}
	}
}
