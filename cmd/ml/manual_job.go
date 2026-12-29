package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

// runSelectedMLJob loads the normal ML runtime configuration and processes one
// operator-selected job without starting background workers or sidecars.
func runSelectedMLJob(ctx context.Context, rawID string) error {
	parsedID, err := uuid.Parse(rawID)
	if err != nil {
		return fmt.Errorf("invalid ML job UUID %q: %w", rawID, err)
	}
	id := pgtype.UUID{Bytes: parsedID, Valid: true}

	conf, err := config.LoadConfig(ctx)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if conf.DatabaseRetries <= 0 {
		conf.DatabaseRetries = 10
	}
	pool, err := application.OpenDBPoolWithRetry(ctx, *conf)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer pool.Close()
	dbc, err := db.NewDatabaseConnection(ctx, pool)
	if err != nil {
		return fmt.Errorf("initialize database connection: %w", err)
	}
	defer dbc.Close()

	configureRuntimePaths(envOr("RUNTIME_DIR", defaultRuntimeDir))
	downloadsDir := envOr("DOWNLOADS_DIR", "/downloads")
	builtin.Defaults(dbc)
	if root, ok := plugin.LocalRoot(); ok {
		downloadsDir = root
	}
	if err := runtimecfg.Start(ctx, dbc, "ml"); err != nil {
		return fmt.Errorf("initialize live ML settings: %w", err)
	}

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = fmt.Sprintf("pid-%d", os.Getpid())
	}
	workerID := fmt.Sprintf("ml-manual-%s-%s", hostname, parsedID.String())
	ollama := &mlcore.Ollama{
		BaseURL: envOr("OLLAMA_HOST", "http://127.0.0.1:11434"),
		Model:   envOr("CONTEXT_MODEL", mlcore.DefaultContextModel),
	}
	q := dbc.Queries(ctx)
	for {
		job, claimErr := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: id, WorkerID: workerID, MaxAttempts: int32(maxMLAttempts(ctx))})
		if claimErr != nil {
			if !errors.Is(claimErr, pgx.ErrNoRows) {
				return fmt.Errorf("claim ML job %s: %w", parsedID, claimErr)
			}
			current, getErr := q.GetMLJob(ctx, id)
			if errors.Is(getErr, pgx.ErrNoRows) {
				return fmt.Errorf("ML job %s does not exist", parsedID)
			}
			if getErr != nil {
				return fmt.Errorf("read ML job %s after claim refusal: %w", parsedID, getErr)
			}
			return fmt.Errorf("ML job %s is not eligible for explicit processing (status %q)", parsedID, current.Status)
		}

		slog.Info("processing explicitly selected ML job", "id", parsedID.String(), "kind", job.Kind, "video_id", uuidString(job.VideoID))
		if job.Kind == "audio_events" {
			if err := probeAudioEventsRuntime(ctx); err != nil {
				slog.Warn("selected audio events runtime is not ready", "id", parsedID.String(), "error", err)
			}
		}
		processErr := processMLJob(ctx, dbc, job, downloadsDir, ollama)
		status, _, retrySeconds := mlJobOutcome(processErr, job.FailureCount)
		if errors.Is(processErr, vision.ErrYield) {
			// processMLJob stores this retry delay when it checkpoints yielded work.
			timer := time.NewTimer(time.Duration(retrySeconds) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return fmt.Errorf("interrupted while waiting to resume ML job %s: %w", parsedID, ctx.Err())
			case <-timer.C:
			}
			continue
		}
		if status == "succeeded" {
			if err := requireMLJobSucceeded(ctx, q, id); err != nil {
				return err
			}
			return nil
		}
		if processErr == nil {
			return fmt.Errorf("ML job %s finished as %s", parsedID, status)
		}
		return fmt.Errorf("ML job %s finished as %s: %w", parsedID, status, processErr)
	}
}

// runSelectedMLJobCommand recognizes the one-job command before normal worker startup.
func runSelectedMLJobCommand(args []string) (bool, error) {
	if len(args) == 0 || args[0] != "run-job" {
		return false, nil
	}
	if len(args) != 2 {
		return true, fmt.Errorf("usage: ml run-job <UUID>")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return true, runSelectedMLJob(ctx, args[1])
}

// requireMLJobSucceeded confirms the fenced finish update persisted before the
// one-job command reports success.
func requireMLJobSucceeded(ctx context.Context, q *db.Queries, id pgtype.UUID) error {
	job, err := q.GetMLJob(ctx, id)
	if err != nil {
		return fmt.Errorf("verify ML job %s completion: %w", uuidString(id), err)
	}
	if job.Status != "succeeded" {
		return fmt.Errorf("verify ML job %s completion: persisted status is %q", uuidString(id), job.Status)
	}
	return nil
}

// probeAudioEventsRuntime enables the handler only when an enabled YAMNet model
// is already ready on the configured sidecar. It never installs or loads models.
func probeAudioEventsRuntime(ctx context.Context) error {
	audioEventsRuntimeReady.Store(false)
	if runtimecfg.String(ctx, "audio_events.model") != audioevents.ModelYAMNet {
		return fmt.Errorf("audio analysis is disabled")
	}
	client := audioevents.FromEnv()
	if client.URL == "" {
		return fmt.Errorf("AUDIO_EVENTS_URL is not configured")
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	models, err := client.Models(probeCtx)
	if err != nil {
		return fmt.Errorf("query configured audio events sidecar: %w", err)
	}
	if _, ok := audioevents.Ready(models.Models, audioevents.ModelYAMNet); !ok {
		return fmt.Errorf("configured audio events sidecar does not report ready YAMNet")
	}
	audioEventsRuntimeReady.Store(true)
	return nil
}
