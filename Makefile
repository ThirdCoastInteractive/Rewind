PLAYWRIGHT ?= pnpm exec playwright
.DEFAULT_GOAL := help

BINDIR ?= bin/local

# Keep GPU compiler layers out of Docker Desktop's small shared cache.
# This selects the builder for this make invocation, not other projects.
BUILDX_BUILDER ?= rewind
export BUILDX_BUILDER
PYTHON ?= python

# Source-build stack. docker-compose.yml is the install file and only pulls images.
DEV_COMPOSE := docker-compose.dev.yml
COMPOSE := docker compose -f $(DEV_COMPOSE) -f docker-compose.observability.yml

# Optional standalone runtime images; public service builds remain self-contained.
RUNTIME_FFMPEG_DEBIAN ?= rewind-runtime-ffmpeg-debian:local
RUNTIME_FFMPEG_ALPINE ?= rewind-runtime-ffmpeg-alpine:local

.PHONY: help up up-fast up-web up-workers up-ml observability-up observability-down observability-check observability-performance observability-slow-traces observability-search observability-search-sql observability-video-page observability-slow-sql vendor build-cache build-cache-reconfigure runtime-bases runtime-bases-force down logs status clean generate sqlc templ assets build test test-js lint lint-template-go-files lint-uuid-parse lint-release lint-sqlc release-audit release-gates e2e show-notes-migrate show-notes-preflight test-censor-alignment-migration setup vision-install-canary vision-lock vision-canary vision-model-canary audit-downloads

help:
	@echo "Usage: make [target]"
	@echo ""
	@echo "Install: docker compose up -d   (published images; not this Makefile)"
	@echo "This checkout: make up           (builds from source)"
	@echo ""
	@echo "  up                 Dev stack. Docker cache skips unchanged images, then starts them"
	@echo "  up-fast            Start stack without building"
	@echo "  up-web             Build and start rewind only"
	@echo "  up-workers         Same as up-web"
	@echo "  up-ml              Build and start rewind-ml only"
	@echo "  observability-up   Start the dev stack with ClickStack tracing enabled"
	@echo "  observability-down Stop the local ClickStack sidecar"
	@echo "  observability-check  Count traces stored in ClickStack"
	@echo "  observability-dvr  Inspect player events, byte ranges and live publishing"
	@echo "  observability-performance  Summarize recent span latency"
	@echo "  observability-slow-traces  Show child spans for slow HTTP requests"
	@echo "  observability-search  Inspect recent video-library search traces"
	@echo "  observability-search-sql  Inspect search query spans and latency"
	@echo "  observability-video-page  Inspect slow video page traces"
	@echo "  observability-slow-sql  Identify slow SQL query templates from traces"
	@echo "  vendor             Regenerate the checked-in Go dependency vendor tree"
	@echo "  migrate            Run database migrations (rewind migrate)"
	@echo "  build-cache        Ensure the persistent Rewind builder exists"
	@echo "  build-cache-reconfigure Recreate builder with checked-in GC config, preserving cache state"
	@echo "  runtime-bases      Build shared ffmpeg bases if missing (slow, rare)"
	@echo "  runtime-bases-force  Rebuild bases from scratch (no cache)"
	@echo "  down               Stop all services"
	@echo "  logs               Tail logs from all services"
	@echo "  status             Show service status"
	@echo "  clean              Stop services and remove volumes"
	@echo "  generate           Run sqlc + templ + assets"
	@echo "  build              Build all Go binaries"
	@echo "  test               Run Go tests"
	@echo "  test-tools         Test release guardrails in disposable repositories"
	@echo "  test-js            Run all JavaScript unit tests"
	@echo "  release-gates      Run release guardrails and regression tests"
	@echo "  e2e                Run Playwright E2E tests"
	@echo "  show-notes-migrate  Backfill collaborative Markdown documents"
	@echo "  show-notes-preflight Verify every note is safe for workspace cutover"
	@echo "  lint               Run code-pattern guardrails"
	@echo "  lint-templ         Check for component calls rendered as plain text"
	@echo ""
	@echo "Performance testing:"
	@echo "  perf            Run all sitespeed.io page tests"
	@echo "  perf-player     Run video player performance tests (longest video)"
	@echo "  perf-scroll     Run scroll/CLS tests on videos page"
	@echo "  perf-editors    Run stitch/compose editor tests"
	@echo "  perf-admin      Run admin page tests"
	@echo "  perf-graphite   Run all tests and send metrics to Graphite"
	@echo "  perf-dashboards Start Grafana + Graphite dashboards"
	@echo "  perf-clean      Remove sitespeed.io results"

setup:
	go install github.com/a-h/templ/cmd/templ@latest
	go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest
	pnpm install

# Bootstrap once; later invocations reuse this builder and its cache volume.
build-cache:
	@docker buildx inspect "$(BUILDX_BUILDER)" >/dev/null 2>&1 || \
		docker buildx create --name "$(BUILDX_BUILDER)" --driver docker-container \
		--driver-opt default-load=true --buildkitd-config docker/buildkitd.toml
	@docker buildx inspect --bootstrap "$(BUILDX_BUILDER)" >/dev/null
	@echo "Build cache: $(BUILDX_BUILDER)"

# Explicit repair for builders created before docker/buildkitd.toml changed.
# Run only after builds have finished; keep-state retains BuildKit's cache volume.
build-cache-reconfigure:
	docker buildx rm --keep-state "$(BUILDX_BUILDER)"
	docker buildx create --name "$(BUILDX_BUILDER)" --driver docker-container \
		--driver-opt default-load=true --buildkitd-config docker/buildkitd.toml
	docker buildx inspect --bootstrap "$(BUILDX_BUILDER)"

.PHONY: test-build-cache
test-build-cache: build-cache
	$(PYTHON) scripts/check-build-cache.py --builder "$(BUILDX_BUILDER)"

runtime-bases: build-cache
	@if ! docker image inspect $(RUNTIME_FFMPEG_DEBIAN) >/dev/null 2>&1; then \
		echo "==> building $(RUNTIME_FFMPEG_DEBIAN) (ffmpeg via apt, one-time)"; \
		docker build -t $(RUNTIME_FFMPEG_DEBIAN) -f docker/runtime-ffmpeg-debian.Dockerfile docker/; \
	else echo "ok  $(RUNTIME_FFMPEG_DEBIAN)"; fi
	@if ! docker image inspect $(RUNTIME_FFMPEG_ALPINE) >/dev/null 2>&1; then \
		echo "==> building $(RUNTIME_FFMPEG_ALPINE) (ffmpeg via apk, one-time)"; \
		docker build -t $(RUNTIME_FFMPEG_ALPINE) -f docker/runtime-ffmpeg-alpine.Dockerfile docker/; \
	else echo "ok  $(RUNTIME_FFMPEG_ALPINE)"; fi

runtime-bases-force: build-cache
	docker build --no-cache -t $(RUNTIME_FFMPEG_DEBIAN) -f docker/runtime-ffmpeg-debian.Dockerfile docker/
	docker build --no-cache -t $(RUNTIME_FFMPEG_ALPINE) -f docker/runtime-ffmpeg-alpine.Dockerfile docker/

# Build with Docker's cache, then start. Ollama / vision wheels live in
# ./bin/runtime and are not part of the image.
up: build-cache
	$(PYTHON) scripts/compose-up.py $(UP_ARGS)

# No image builds — just start whatever is already built.
up-fast:
	$(PYTHON) scripts/compose-up.py --no-build

# Build and start rewind only.
up-web: build-cache
	$(PYTHON) scripts/compose-up.py --force rewind

up-workers: build-cache
	$(PYTHON) scripts/compose-up.py --force rewind

up-ml: build-cache
	$(PYTHON) scripts/compose-up.py --force rewind-ml

vendor:
	go mod tidy
	go mod vendor
	git apply --directory=vendor/github.com/modelcontextprotocol/go-sdk patches/go-sdk-v1.7.0-streamable.patch

OBS_COMPOSE := $(COMPOSE)

observability-up: up

observability-down:
	$(OBS_COMPOSE) stop clickstack

.PHONY: observability-dvr
observability-dvr:
	$(COMPOSE) exec -T clickstack clickhouse-client --query "SELECT Timestamp, SpanName, SpanAttributes['video.id'] AS video, SpanAttributes['playback.id'] AS playback, SpanAttributes['playback.event'] AS event, SpanAttributes['playback.elapsed_ms'] AS client_ms, SpanAttributes['playback.target_ms'] AS target_ms, SpanAttributes['playback.buffered_ms'] AS buffer_ms, SpanAttributes['dvr.first_byte'] AS first_byte, SpanAttributes['http.response.body.size'] AS bytes, SpanAttributes['dvr.through_s'] AS through_s, round(Duration/1e6, 1) AS span_ms, TraceId FROM default.otel_traces WHERE Timestamp >= now() - INTERVAL 15 MINUTE AND ServiceName = 'rewind' AND startsWith(SpanName,'dvr.') ORDER BY Timestamp DESC LIMIT 50"

observability-check:
	$(COMPOSE) exec -T clickstack clickhouse-client --query "SELECT ServiceName, SpanName, max(Timestamp) AS newest_span, count() AS spans_last_5m FROM default.otel_traces WHERE Timestamp >= now() - INTERVAL 5 MINUTE GROUP BY ServiceName, SpanName ORDER BY spans_last_5m DESC LIMIT 20"

observability-performance:
	$(COMPOSE) exec -T clickstack clickhouse-client --query "SELECT SpanName, count() AS spans, round(quantileTDigest(0.50)(Duration) / 1000000, 1) AS p50_ms, round(quantileTDigest(0.95)(Duration) / 1000000, 1) AS p95_ms, round(max(Duration) / 1000000, 1) AS max_ms FROM default.otel_traces WHERE ServiceName = 'rewind' AND Timestamp >= now() - INTERVAL 30 MINUTE GROUP BY SpanName ORDER BY p95_ms DESC LIMIT 30"

observability-slow-traces:
	$(COMPOSE) exec -T clickstack clickhouse-client --query "WITH slow_http AS (SELECT TraceId, SpanId, SpanName AS request, Duration AS request_ns FROM default.otel_traces WHERE ServiceName = 'rewind' AND Timestamp >= now() - INTERVAL 30 MINUTE AND (startsWith(SpanName, 'GET ') OR startsWith(SpanName, 'POST ') OR startsWith(SpanName, 'PUT ') OR startsWith(SpanName, 'DELETE ')) AND NOT endsWith(SpanName, '/stream') ORDER BY Duration DESC LIMIT 20) SELECT r.request, round(r.request_ns / 1000000, 1) AS request_ms, s.SpanName AS child_span, round(s.Duration / 1000000, 1) AS child_ms FROM slow_http AS r LEFT JOIN default.otel_traces AS s ON s.TraceId = r.TraceId AND s.ParentSpanId = r.SpanId ORDER BY request_ms DESC LIMIT 80"

observability-search:
	$(COMPOSE) exec -T clickstack clickhouse-client --query "WITH search_requests AS (SELECT TraceId, SpanId, SpanName AS request, Duration AS request_ns FROM default.otel_traces WHERE ServiceName = 'rewind' AND SpanName IN ('GET /api/videos/index', 'GET /api/videos/catalog') AND Timestamp >= now() - INTERVAL 30 MINUTE ORDER BY Duration DESC LIMIT 10) SELECT r.request, round(r.request_ns / 1000000, 1) AS request_ms, s.SpanName AS child_span, round(s.Duration / 1000000, 1) AS child_ms, substring(s.SpanAttributes['db.query.text'], 1, 180) AS query_start FROM search_requests AS r LEFT JOIN default.otel_traces AS s ON s.TraceId = r.TraceId AND s.ParentSpanId = r.SpanId ORDER BY request_ms DESC, child_ms DESC LIMIT 100"

observability-search-sql:
	$(COMPOSE) exec -T clickstack clickhouse-client --query "SELECT SpanName, SpanAttributes['search.source'] AS source, count() AS samples, round(quantileTDigest(0.50)(Duration) / 1000000, 1) AS p50_ms, round(quantileTDigest(0.95)(Duration) / 1000000, 1) AS p95_ms, round(max(Duration) / 1000000, 1) AS max_ms, substring(SpanAttributes['db.query.text'], 1, 180) AS query_start FROM default.otel_traces WHERE ServiceName = 'rewind' AND Timestamp >= now() - INTERVAL 30 MINUTE AND (SpanName = 'video.library.search' OR SpanAttributes['db.query.text'] LIKE '%ListVideosPaginated%' OR SpanAttributes['db.query.text'] LIKE '%ListCatalogCandidates%') GROUP BY SpanName, source, query_start ORDER BY p95_ms DESC"

observability-video-page:
	$(COMPOSE) exec -T clickstack clickhouse-client --query "WITH pages AS (SELECT TraceId, SpanId, SpanName AS request, Duration AS request_ns FROM default.otel_traces WHERE ServiceName = 'rewind' AND SpanName = 'GET /videos/:id' AND Timestamp >= now() - INTERVAL 30 MINUTE ORDER BY Duration DESC LIMIT 10) SELECT p.request, round(p.request_ns / 1000000, 1) AS request_ms, s.SpanName AS child_span, round(s.Duration / 1000000, 1) AS child_ms, substring(s.SpanAttributes['db.query.text'], 1, 100) AS query_start FROM pages AS p LEFT JOIN default.otel_traces AS s ON s.TraceId = p.TraceId AND s.ParentSpanId = p.SpanId ORDER BY request_ms DESC, child_ms DESC LIMIT 100"

observability-slow-sql:
	$(COMPOSE) exec -T clickstack clickhouse-client --query "SELECT SpanName, count() AS samples, round(quantileTDigest(0.50)(Duration) / 1000000, 1) AS p50_ms, round(quantileTDigest(0.95)(Duration) / 1000000, 1) AS p95_ms, round(max(Duration) / 1000000, 1) AS max_ms, substring(SpanAttributes['db.query.text'], 1, 180) AS query_start FROM default.otel_traces WHERE ServiceName = 'rewind' AND SpanName IN ('SELECT','UPDATE','INSERT','DELETE','WITH') AND Timestamp >= now() - INTERVAL 30 MINUTE GROUP BY SpanName, query_start ORDER BY p95_ms DESC LIMIT 20"

.PHONY: migrate
migrate: build-cache
	$(COMPOSE) run --rm --build --no-deps rewind migrate

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs --tail 30 -f

status:
	$(COMPOSE) ps

.PHONY: audit-downloads
audit-downloads:
	pwsh -File scripts/audit-download-directories.ps1

clean:
	$(COMPOSE) down -v

# Development targets

generate: sqlc templ assets

SQLC_CONFIG ?= internal/db/sql/sqlc.yaml
.PHONY: sync-extensions test-extension-presentation test-extension-pack test-extension-marks
sync-extensions:
	node scripts/sync-extension-common.js

test-extension-presentation: sync-extensions
	node --test tests/extension-presentation.test.mjs extensions/extension-common/extension_flows.test.js

test-extension-pack: sync-extensions
	go test ./internal/extensionpack

test-extension-marks: sync-extensions
	node --test extensions/extension-common/mark_bar_lifecycle.test.js extensions/extension-common/inspect_page_live.test.js extensions/extension-common/background_marks.test.js extensions/extension-common/archive_buttons.test.js extensions/extension-common/thumbnail_archive.test.js
	node node_modules/@playwright/test/cli.js test tests/e2e/extension-mark-bar.spec.ts --project=chromium

sqlc:
	sqlc generate -f $(SQLC_CONFIG)

templ: lint-templ
	templ fmt cmd/web/templates
	templ generate -path cmd/web/templates

assets:
	pnpm run build

build: generate
	go build -o $(BINDIR)/rewind ./cmd/web
	go build -o $(BINDIR)/web ./cmd/web
	go build -o $(BINDIR)/sfu ./cmd/sfu
	go build -o $(BINDIR)/downloader ./cmd/downloader
	go build -o $(BINDIR)/ingest ./cmd/ingest
	go build -o $(BINDIR)/encoder ./cmd/encoder
	go build -o $(BINDIR)/ml ./cmd/ml
	go build -o $(BINDIR)/pg-migrator ./cmd/pg-migrator

.PHONY: build-web
build-web: generate
	go build -o $(BINDIR)/web ./cmd/web

.PHONY: build-ml
build-ml:
	go build -o $(BINDIR)/ml ./cmd/ml

TEST_PACKAGES ?= ./...
test:
	go test $(TEST_PACKAGES)

.PHONY: test-ytdlp-segments
test-ytdlp-segments:
	$(PYTHON) scripts/test-ytdlp-segments.py

.PHONY: reset-creator-groupings test-creators test-creators-integration test-creators-suggestions test-creators-mcp test-creators-suggestions-integration
reset-creator-groupings:
	$(COMPOSE) exec -T rewind ./rewind reset-creator-groupings

test-creators:
	go test ./internal/creators

.PHONY: test-creators-ui
test-creators-ui:
	go test ./cmd/web/templates ./cmd/web/handlers/api/creator_api

.PHONY: e2e-creators
e2e-creators:
	$(PLAYWRIGHT) test tests/e2e/creators.spec.ts

.PHONY: test-derived-assets
test-derived-assets:
	go test ./internal/ingest -run '^(TestForced|TestPublishStagedAsset|TestEnsureSeekAssets)' -count=1 -v

test-creators-integration:
	go test -tags=integration ./internal/integration -run CreatorGrouping -count=1 -v

.PHONY: test-user-library-integration
test-user-library-integration:
	go test -tags=integration ./internal/integration -run UserLibrary -count=1 -v

.PHONY: test-studio-library-integration
test-studio-library-integration:
	go test -tags=integration ./internal/integration -run StudioLibrary -count=1 -v

.PHONY: test-creative-sharing-integration
test-creative-sharing-integration:
	go test -tags=integration ./internal/integration -run CreativeShared -count=1 -v

test-creators-suggestions:
	go test ./internal/creatorlink ./internal/ingest ./cmd/web/handlers/content

test-creators-mcp:
	go test ./internal/mcp

test-creators-suggestions-integration:
	CREATORLINK_TEST_DSN='postgres://rewind_test:disposable-test-only@localhost:15439/rewind_test?sslmode=disable' go test ./internal/creatorlink -run TestDismissExactPersistsAndMembershipRefreshes -count=1 -v

.PHONY: test-stitch-core
test-stitch-core:
	go test ./internal/stitch
.PHONY: test-stitch-integration
test-stitch-integration:
	go test -tags=integration ./internal/integration -run Stitch -count=1 -v

test-censor-alignment-migration:
	go test -tags=integration ./internal/integration -run CensorAlignmentMigration -count=1 -v

.PHONY: test-stitch-render test-stitch-client
test-stitch-render:
	go test -tags=integration ./internal/encode -run Canonical -count=1 -v

test-stitch-client:
	node --test tests/stitch-workspace.behavior.test.mjs static/js/lib/stitch-live-playback.test.js static/js/lib/stitch-look-preview.test.js static/js/lib/stitch-timeline.test.js static/js/lib/stitch-waveform.test.js

.PHONY: e2e-stitch-live-preview e2e-stitch-workspace
e2e-stitch-live-preview:
	$(PLAYWRIGHT) test tests/e2e/stitch-live-preview-morph.spec.ts --project=chromium

e2e-stitch-workspace:
	$(PLAYWRIGHT) test tests/e2e/stitch-workspace-layout.spec.ts --project=chromium --output=test-results/stitch-workspace-run

.PHONY: test-stitch-mcp
test-stitch-mcp:
	go test -tags=integration ./internal/mcp -run TestStitchEditorMCP -count=1 -v

.PHONY: test-generation-retry
test-generation-retry:
	go test ./cmd/ml/... ./cmd/web/handlers/api/video_api ./cmd/web/templates ./internal/contextwindow ./internal/transcription

.PHONY: test-audio-analysis test-analysis-integration
test-audio-analysis:
	go test ./internal/audioevents ./internal/analysistimeline ./internal/clipjudge ./internal/speakeridentity ./internal/voicematch ./cmd/ml/... ./internal/modelruntime ./internal/runtimecfg ./internal/contextwindow ./internal/events ./pkg/plugin/... ./cmd/web/templates ./cmd/web/templates/components ./cmd/web/handlers/api/job_api ./cmd/web/handlers/api/video_api
	$(PYTHON) -m unittest discover -s services/audio_events -p "test_*.py"

test-analysis-integration:
	go test -p 1 -tags=integration ./internal/integration ./cmd/ml -run 'TestAnalysis|TestGuidedGenerationRetry|TestRequireMLJobSucceeded|TestSpeakerIdentity|TestVoiceMatch' -count=1 -v

.PHONY: test-ml-queue-integration
test-ml-queue-integration:
	go test -p 1 -tags=integration ./internal/integration -run 'TestAnalysisMLClaimCapsTerminalizeOverCapJobsIncludingTranscription|TestAnalysisMLPriorityAgingKeepsUrgentAheadAndClaimsOldBackground|TestAnalysisContextCoverageMaintenanceStopsAfterTerminalFailure' -count=1 -v

.PHONY: test-voice-runtime
test-voice-runtime:
	$(PYTHON) -m pytest -q services/diarize/test_voice_embeddings.py services/diarize/test_voice_routes.py services/diarize/test_segments.py

.PHONY: test-tools
test-tools:
	bash scripts/test-release.sh

.PHONY: test-js
test-js:
	node scripts/test-js.mjs

.PHONY: release-audit
release-audit: test-js
	go test -p 1 -tags=releaseaudit ./internal/integration ./internal/agent ./cmd/web/handlers/api/shownote_api -run 'TestV003|TestV010|TestFollowupRetains|TestOfflineScene' -count=1

.PHONY: release-gates
release-gates: test test-stitch-client test-tools lint release-audit integration-test

.PHONY: vision-build vision-test vision-install postgres-vector-build integration-up integration-down integration-test
VISION_MODEL ?= ViT-B-32__openai
VISION_LICENSE_ARGS ?=
vision-build: build-cache
	docker compose -f docker-compose.integration.yml build vision

vision-test:
	docker compose -f docker-compose.integration.yml run --rm --no-deps vision

vision-install:
	$(COMPOSE) run --rm --no-deps vision-model-storage $(VISION_MODEL)
	$(COMPOSE) run --rm --no-deps -w /opt/vision rewind-ml python3 models.py $(VISION_MODEL) $(VISION_LICENSE_ARGS)

vision-install-canary:
	docker compose -f docker-compose.integration.yml run --rm --no-deps -e VISION_MODEL_DIR=/models/vision -v ./bin/models/vision:/models/vision vision python3 models.py $(VISION_MODEL) $(VISION_LICENSE_ARGS)

vision-lock:
	$(PYTHON) scripts/atomic_vision_lock.py

vision-canary:
	docker compose -f docker-compose.integration.yml run --rm --no-deps -e VISION_MODEL_DIR=/models/vision -v ./bin/models/vision:/models/vision:ro -v ./services/vision:/app:ro vision python3 model_canary.py

postgres-vector-build: build-cache
	docker compose -f docker-compose.integration.yml build postgres

integration-up:
	docker compose -f docker-compose.integration.yml up -d --wait postgres

integration-down:
	docker compose -f docker-compose.integration.yml down

integration-test:
	go test -tags=integration ./internal/integration -count=1 -v
	go test -tags=integration ./internal/mcp -count=1 -v
	NETWORK_QUERY_TEST_DSN='postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable' go test ./cmd/web/handlers/content -run TestCommenterNetworkSparseCandidatesSynthetic -count=1 -v
	TRANSCRIPTION_TEST_DSN='postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable' go test ./internal/transcription -run TestAlignWordsRangeInsertKeepsTranscriptText -count=1 -v
	go test -tags=integration ./internal/encode -run TestFindAndLockPendingStitchJobFairness -count=1

.PHONY: agent-model-test
agent-model-test:
	go test -tags=realmodel ./internal/agent -run TestQwenArchiveCompilation -count=1 -v -timeout 15m

e2e:
	$(PLAYWRIGHT) test

.PHONY: e2e-exports
e2e-exports:
	$(PLAYWRIGHT) test tests/e2e/exports-queue.spec.ts --project=chromium

.PHONY: test-thumbnail-canvas e2e-thumbnails
test-thumbnail-canvas:
	$(PLAYWRIGHT) test tests/e2e/thumbnail-canvas.spec.ts --project=chromium

e2e-thumbnails:
	$(PLAYWRIGHT) test tests/e2e/thumbnail.spec.ts tests/e2e/thumbnail-canvas.spec.ts --project=chromium

show-notes-migrate: build-cache
	$(COMPOSE) run --rm --build --no-deps --entrypoint ./show-note-workspace rewind

show-notes-preflight: build-cache
	$(COMPOSE) run --rm --build --no-deps --entrypoint ./show-note-workspace rewind --preflight

release:
	@echo "Squashing master → public/main (private paths excluded, ThirdCoast identity)..."
	git fetch public
	git checkout -b release-squash public/main
	git merge --squash origin/master
	bash scripts/check-release.sh --strip-index
	git restore --worktree -- AGENTS.md CLAUDE.md .grok .claude 2>/dev/null || true
	bash scripts/check-release.sh
	@read -p "Commit message (e.g. 'release: HLS player + faststart'): " msg && \
		GIT_AUTHOR_NAME=ThirdCoast GIT_AUTHOR_EMAIL=git@thirdcoast.tv \
		GIT_COMMITTER_NAME=ThirdCoast GIT_COMMITTER_EMAIL=git@thirdcoast.tv \
		git commit -m "$$msg"
	bash scripts/check-release.sh --commit HEAD
	git push public HEAD:main
	git checkout master
	git branch -D release-squash
	@echo "Done. public/main updated."

# Lint / code-pattern guardrails — run these in CI to prevent regression.

lint: lint-template-go-files lint-uuid-parse lint-release lint-sqlc

lint-sqlc:
	go run ./cmd/lint-sqlc

lint-release:
	bash scripts/check-release.sh

.PHONY: lint-templ
lint-templ:
	go test -count=1 ./cmd/web/internal/templcheck

lint-template-go-files: lint-templ
	@echo "Checking template source and generated output..."
	@FOUND=$$(find cmd/web/templates -type f -name '*.go' ! -name '*_templ.go' ! -name '*_test.go' 2>/dev/null | grep -Ev '^(cmd/web/templates/(helpers|audio_analysis|calendar_model|censor_lexicon|clipart_account|ingest_job_label|investigate_graph|jobs_list|jobs_time|model_picker|network_commenters|network_wiki|people_appearances|people_batch_merge|people_hub|people_voice|runtime_health_banner|scene_channels|settings_webhooks|stitch_caption_preview_helpers|stitch_editor_share|stitch_proposal|timeline_model|video_processing|video_suggestions|watch_context|word_repair_ui|wiki_browse_model|wiki_color|youtube_upload_view)\.go|cmd/web/templates/components/(ssr_types|clip_permissions|speaker_badge_group|speaker_swatch|ui_types)\.go)$$' || true); \
	if [ -n "$$FOUND" ]; then \
		echo "FAIL: unexpected hand-written production Go files found in templates package:"; \
		echo "$$FOUND"; \
		echo "Add intentional view support code to the explicit allowlist or move it out of templates."; \
		exit 1; \
	fi
	@FOUND=$$(find cmd/web/templates -name '*.templ' -print 2>/dev/null | while IFS= read -r source; do generated="$${source%.templ}_templ.go"; if [ ! -f "$$generated" ]; then echo "$$source -> $$generated"; fi; done); \
	if [ -n "$$FOUND" ]; then \
		echo "FAIL: Generated template output is missing:"; \
		echo "$$FOUND"; \
		echo "Run make templ to regenerate template output."; \
		exit 1; \
	fi
	@echo "OK: every .templ file has generated _templ.go output."

lint-uuid-parse:
	@echo "Checking for inline UUID parsing (use common.RequireUUIDParam)..."
	@FOUND=$$(grep -rn 'pgtype\.UUID' cmd/web/handlers/ --include='*.go' \
		| grep -v '_test\.go' \
		| grep -v 'common/' \
		| grep '\.Scan(c\.Param' || true); \
	if [ -n "$$FOUND" ]; then \
		echo "FAIL: Inline UUID parsing found — use common.RequireUUIDParam instead:"; \
		echo "$$FOUND"; \
		exit 1; \
	fi
	@echo "OK: no inline UUID parsing in handlers."

# Performance testing targets (sitespeed.io)

SITESPEED_ITERATIONS ?= 3
SITESPEED_RUN = $(COMPOSE) run --rm sitespeed

.PHONY: perf perf-player perf-scroll perf-editors perf-admin perf-graphite perf-dashboards perf-clean

perf:
	$(SITESPEED_RUN) --multi /scripts/main-pages.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json

perf-player:
	$(SITESPEED_RUN) --multi /scripts/video-player.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json

perf-scroll:
	$(SITESPEED_RUN) --multi /scripts/scroll-test.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json

perf-editors:
	$(SITESPEED_RUN) --multi /scripts/suites/editors.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json

perf-admin:
	$(SITESPEED_RUN) --multi /scripts/suites/admin.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json

perf-graphite:
	$(COMPOSE) --profile perf up -d graphite
	sleep 5
	$(SITESPEED_RUN) --multi /scripts/main-pages.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json --graphite.host graphite
	$(SITESPEED_RUN) --multi /scripts/video-player.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json --graphite.host graphite
	$(SITESPEED_RUN) --multi /scripts/scroll-test.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json --graphite.host graphite
	$(SITESPEED_RUN) --multi /scripts/suites/editors.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json --graphite.host graphite
	$(SITESPEED_RUN) --multi /scripts/suites/admin.mjs -n $(SITESPEED_ITERATIONS) --budget.configPath /config/budgets.json --graphite.host graphite

perf-dashboards:
	$(COMPOSE) --profile perf up -d graphite grafana
	@echo "Grafana: http://localhost:3000 (admin/admin)"
	@echo "Graphite: http://localhost:8080"

perf-clean:
	rm -rf bin/dev/sitespeed/results/*
	rm -rf bin/dev/sitespeed/video/*

# Full inference diagnostics use explicit installed models and never modify media.
.PHONY: ml-canary vision-cuda-build vision-cuda-canary
ml-canary:
	$(COMPOSE) -f docker-compose.gpu.yml run --rm --no-deps -e CANARY_CONTEXT=32768 -v $(CURDIR)/scripts/ml-canary.sh:/tmp/ml-canary.sh:ro --entrypoint sh rewind-ml /tmp/ml-canary.sh
vision-cuda-build: build-cache
	docker build -f ml.Dockerfile --target runtime-cuda -t rewind-ml:cuda-test .
vision-cuda-canary:
	docker run --rm --gpus all -e VISION_MODEL_DIR=/models/vision -v $(CURDIR)/bin/models/vision:/models/vision:ro -v $(CURDIR)/services/vision:/app:ro rewind-ml:cuda-test python3 /app/gpu_canary.py

.PHONY: agent-handshake-test
agent-handshake-test:
	go test -tags=agenthandshake ./internal/agentprotocol -run TestInstalledProviderHandshake -count=1 -v -timeout 1m









.PHONY: test-channel-identities
test-channel-identities:
	go test ./internal/channelid ./internal/creators ./internal/creatorlink ./internal/ingest ./cmd/web/handlers/api/watch_api

.PHONY: test-storage-purge test-multicam-integration
test-storage-purge:
	go test ./cmd/web/handlers/api/video_api ./cmd/web/handlers/admin -run 'TestMediaPurge' -count=1

test-multicam-integration:
	go test -tags=integration ./cmd/web/handlers/api/clip_api -run TestMulticamCensorOptionsStayInvisibleUntilCommit -count=1

.PHONY: capture-readme-media capture-marketing-media check-capture-media
capture-readme-media:
	node scripts/capture-readme-screenshots.js
capture-marketing-media:
	node scripts/capture-tweet-media.js
check-capture-media:
	node scripts/check-capture-media.js
.PHONY: build-migrator
build-migrator:
	go build -o $(BINDIR)/pg-migrator ./cmd/pg-migrator

.PHONY: prepare-media-fixture seed-media-fixture seed-media-fixture-features
prepare-media-fixture:
	node scripts/prepare-media-fixture.js
seed-media-fixture:
	node scripts/seed-media-fixture.js
seed-media-fixture-features:
	go run ./scripts/media-fixture

# Auth-free functional browser regression; run make assets first after JS edits.
.PHONY: test-transcript-browser test-video-playable-browser
test-transcript-browser:
	node scripts/check-transcript-browser.cjs

# Auth-free DataStar regression for playable-state and duration fragments.
test-video-playable-browser:
	node scripts/check-video-playable-browser.cjs

.PHONY: test-textcls-runtime
test-textcls-runtime:
	$(PYTHON) -m pytest -q services/textcls/test_service.py

.PHONY: test-audio-region-policy
test-audio-region-policy:
	$(PYTHON) -m unittest discover -s services/audio_events -p "test_*.py"
	$(PYTHON) -m pytest -q services/diarize/test_inference.py services/diarize/test_voice_routes.py

# Auth-free visual + geometry checks; run make assets after template/CSS edits.
.PHONY: test-processing-browser
test-processing-browser:
	node scripts/check-processing-browser.cjs

.PHONY: vision-model-canary
vision-model-canary: vision-canary
