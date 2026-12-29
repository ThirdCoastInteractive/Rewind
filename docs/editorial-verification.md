# Verify self-hosted clipping

Use a disposable PostgreSQL instance with the vector extension and a role that can create temporary databases. These tests generate users, episodes, artworks and review records. They leave records in the test database. Never point them at your library.

From the source checkout, start the isolated Compose project. The following commands use Bash and the database credentials defined in `docker-compose.integration.yml`. Install the repository's Go and frontend build dependencies and FFmpeg before running the suite.

```sh
docker compose -f docker-compose.integration.yml up -d --wait postgres
export REWIND_EDITORIAL_TEST_URL='postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable'
REWIND_PREPARE_EDITORIAL_TEST_DB=1 go test -count=1 ./internal/db -run '^TestPrepareEditorialDatabase$'
go test -count=1 ./internal/db -run '^TestEditorialUpgrade$'
go test -count=1 ./internal/editorial ./internal/modelruntime ./internal/modeldownloads
REWIND_MODEL_BROWSER=1 go test -count=1 ./cmd/web/templates ./cmd/web/internal/web -run TestModelWorkspace
go test -count=1 ./internal/mcp ./cmd/web/internal/web -run 'TestEditorial|TestProductSkillToolIndex'
node scripts/test-js.mjs
```

For the complete Chromium workflow, install the locked development dependencies, build the browser and run the fixture with FFmpeg available.

```sh
pnpm install --frozen-lockfile
pnpm build
pnpm exec playwright install chromium
REWIND_EDITORIAL_BROWSER=1 go test -count=1 ./cmd/web/internal/web -run '^TestEditorialHTTPPostgres$'
```

This test creates and removes its own database on the disposable server. It uses generated video and audio, a real browser session and scoped agent credentials. It exercises authenticated MCP connection and revocation, assistant submission, timeline assembly, media preview cancellation and playback, categorized revision requests, resubmission, approvals and drops. The fixture prepares artwork from a decoded frame. It leaves publication disabled. Test inference separately with the local model command below.

Run `make integration-test` on the disposable Compose service to exercise media cleanup, caption rendering, exports and the MCP editing suite. The integration fixtures migrate an empty PostgreSQL database once and clone it for each independent archive. They check that assignment media blocks cleanup, unrelated footage can still be removed and new links cannot race a deletion claim.

The upgrade test creates its own database at migration 255 and compares saved projects, edits, grants, tokens, feedback and source records after a failed migration and a successful retry. The workflow tests use synthetic recordings. They exercise overlapping source ranges, nested exports, a longer Shorts batch, a paused assignment, competing agents, expiry, restoration of checkpoints, revision conflicts and human review.

## Optional client and model tests

Run these separately to identify which dependency is missing. Keep the same disposable database configuration.

- With Chromium, Playwright and the built frontend available, run `REWIND_EDITORIAL_BROWSER=1 go test -count=1 ./cmd/web/internal/web -run TestEditorialHTTP`. The browser exercises assignment creation and local assistant delegation with a signed-in fixture account.
- With the Codex CLI on PATH, run `REWIND_TEST_CODEX=1 go test -count=1 ./internal/mcp -run TestEditorialSession`. This creates an isolated client home, passes a temporary credential by environment variable and checks authenticated tool discovery. The HTTP fixture verifies a revoked credential cannot continue its session.
- With a local `rewind-ml` service running and Qwen 3.5 4B installed, run `go test -tags realmodel -count=1 ./internal/agent -run '^TestRealEditorialAssignment$'` for a synthetic assignment. To test recovery and creative selection on a private recording, set `REWIND_REPLAY_SNAPSHOT` and `REWIND_REPLAY_MEDIA` to the absolute paths described below and run `go test -tags realmodel -count=1 -timeout 12m -v ./internal/agent -run '^TestRealEditorial(Assignment|Selection)$'`. Use a migrated disposable `rewind_test` database on `127.0.0.1` port 15439 or 16556. The private tests use the local Qwen runtime and leave their drafts in that database. Keep the verbose output private.
  - The assignment test loads the transcript, expires a previous editor's lease and checks that the model reclaims the task while preserving the previous checkpoint.
  - The selection test asks the model to choose between two transcript windows, explain the choice, write a title and assemble an editable portrait draft through MCP. It checks the saved range, title, revision and review state. By default it uses 1016–1101 and 3217–3319 seconds. To use other moments, add `"selection_windows_us": [[120000000,210000000],[300000000,420000000]]` to the private snapshot, replacing those examples with two distinct 75–150 second ranges in the recording. Both ranges need transcript cues. The test ends before rendering, approval or publication.
- After all tests, stop only the disposable project with `docker compose -f docker-compose.integration.yml down`. Its PostgreSQL data is ephemeral.

## Updating the tool finder

Change the tool registration and its task group together. Run `REWIND_UPDATE_TOOL_INDEX=1 go test -count=1 ./internal/mcp ./cmd/web/internal/web -run 'TestProductSkillToolIndex|TestEditorialMigrationInventory'`. Review the finder and route inventory and rerun without the update flag. The release suite checks names, input schemas, operation groups, route registration, OpenAPI and Rewind Live isolation.

## Testing a real show

Use a separate copy and leave publishing disabled. Select the full recording, compare existing work and verify source playback. Compare the effective profile and the saved assignment snapshot. Confirm that the full discussion, callbacks and critical reactions survive in the cut. Inspect moving subjects with the project contact sheet and listen through joins and censor marks. Return a title or cover with categorized feedback, repair the edit, compare the revision and resubmit. Confirm approvals and drops survive reconciliation, then close the assignment.


### Replay saved editorial decisions on a real episode

Run this opt-in regression from a developer checkout with private access to the original Compose installation. The source side runs one read-only transaction. It collects transcript, context, historical edits, review notes, rendered asset references and anonymous face rectangles. Keep the snapshot and reports on a private disk outside version control. No test needs an upload credential.

```sh
# Set EPISODE_ID to the recording UUID and PRIVATE to an empty private directory.
python3 scripts/snapshot-editorial-episode.py "$EPISODE_ID" "$PRIVATE/episode.json"
export REWIND_REPLAY_SNAPSHOT="$PRIVATE/episode.json"
export REWIND_REPLAY_ART="$EXPORTS_DIR"
export REWIND_REPLAY_MEDIA="$DOWNLOADS_DIR"
mkdir -p "$PRIVATE/report"
export REWIND_REPLAY_REPORT="$PRIVATE/report"
go test -count=1 -timeout 25m ./internal/mcp -run '^TestEpisodeReplay$' -v
```

Keep `REWIND_EDITORIAL_TEST_URL` set to the disposable localhost database above. Each subtest creates and removes a separate, randomly named database on that server. The harness expects ordinary camera clips at `<downloads>/<video UUID>/<video UUID>.video.mp4`, an English transcript, access to referenced end cards, and rendered covers in the original exports tree. Use the Rewind Linux runtime for caption and audio rendering. For Docker Desktop, build the Linux test executable with `GOOS=linux CGO_ENABLED=0 go test -c ./internal/mcp`. Run it as the web image entry point with `-test.run '^TestEpisodeReplay$' -test.v -test.timeout 25m`. Share the disposable database container's network namespace and use loopback port 5432 inside this namespace. Bind the executable, snapshot, fonts, source folders and artwork read-only. Only the private report directory needs a writable bind mount. Pass the corresponding container paths in the environment variables above.

To run the manual and assistant browser workflow against the same recording, keep those snapshot and media variables set, choose an excerpt start in whole seconds with at least 320 seconds remaining, and use the browser prerequisites above. For example, run `REWIND_BROWSER_START_SECONDS=1800 REWIND_EDITORIAL_BROWSER=1 go test -timeout 8m -count=1 ./cmd/web/internal/web -run '^TestEditorialHTTPPostgres$/^Browser$'`. FFmpeg decodes a private temporary copy. The fixture shifts the recording's cue and word times into the excerpt, renders covers from the recording and exercises the review queue with publication disabled.

The first test reconciles existing projects and verifies that the saved rows remain unchanged. The second uses a fresh database and MCP client to rebuild the selected ranges and their parent relationships. It replays edits and covers, checks the same source intervals, exercises lease recovery and profile rollback, simulates human decisions and verifies the upload queue stays empty. The test uses recorded creative selections. Test model judgment separately.

To exercise a returned edit, add a `repair` object to the private snapshot. Use `project` and `segment` from the affected project, `before_revision` from the edit whose before-image shows the bad crop, `initial_thumbnail` from its earlier rendered thumbnail and `initial_title` from the earlier cut. Set `subject_box` with the observed normalized source rectangle (`x`, `y`, `width`, `height`) and the project's `time_us`. Choose a shot with context evidence that starts at least 1.5 seconds into the edit. The harness verifies clipping, rejection of an unchanged resubmission, caption preservation, corrected framing and re-review. Inspect the before and after PNGs and listen to `join.wav` alongside the structured reports.
