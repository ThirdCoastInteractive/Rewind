# Configuration Reference

Startup settings use environment variables in your `.env` file. Admin manages live settings such as worker counts and model configuration. Copy `.env.example` to get started:

```bash
cp .env.example .env
```

Rewind is three Compose services: `postgres`, `rewind` (web + workers + SFU + migrate), and `rewind-ml` (Whisper, Ollama, vision).

## Required

These must be set before starting Rewind.

| Variable             | Description                                                                                          |
| -------------------- | ---------------------------------------------------------------------------------------------------- |
| `POSTGRES_PASSWORD`  | Password for the PostgreSQL database. The published placeholder `change-me-please` is refused        |
| `SESSION_SECRET`     | Random string used to sign session cookies. `change-me-please` is refused                            |
| `ENCRYPTION_KEY`     | 32-byte hex string for encrypting sensitive data. Generate with `openssl rand -hex 32`. All zeroes are refused |
| `VISION_TOKEN`       | Bearer for the vision API. Required, and it must not be `ENCRYPTION_KEY`                             |
| `DIARIZE_TOKEN`      | Bearer for speaker diarization. Required, and it must not be `ENCRYPTION_KEY`                         |
| `AUDIO_EVENTS_TOKEN` | Bearer for sound-event analysis. Required, and it must not be `ENCRYPTION_KEY`                       |

`REWIND_VERSION` is optional. It selects the GHCR image tag. Git tag `v0.1.0` publishes image tag `0.1.0`. A leading `v` is not an image and returns 404. Leave it unset to follow `latest`.

### Upgrading from 0.2.x

Older `.env.example` files shipped placeholder secrets. Rewind now refuses to start on them, so check `.env` before you pull.

1. Add `VISION_TOKEN`, `DIARIZE_TOKEN`, and `AUDIO_EVENTS_TOKEN`, each a new `openssl rand -hex 32` value. None of them may equal `ENCRYPTION_KEY`.
2. If `SESSION_SECRET` is `change-me-please`, replace it. Everyone is signed out once.
3. If `POSTGRES_PASSWORD` is `change-me-please`, change it inside Postgres first. Postgres reads that variable only when it creates the database, so editing `.env` alone locks Rewind out:

   ```bash
   docker compose exec postgres psql -U rewind -d rewind -c "ALTER USER rewind PASSWORD 'your-new-password';"
   ```

   Then put the same password in `.env`.
4. If `ENCRYPTION_KEY` is all zeroes, replace it. Saved site cookies were encrypted with the old key and can no longer be read. Import them again under **Settings → Connections → Cookies** or from the browser extension.

An instance that already has an admin prints no setup token and keeps its registration setting.

## Server

| Variable         | Default                 | Description                                                              |
| ---------------- | ----------------------- | ------------------------------------------------------------------------ |
| `WEBSERVER_PORT` | `8080`                  | Port the web UI listens on                                               |
| `WEBSERVER_HOST` | `0.0.0.0`               | Bind address for the web server                                          |
| `BASE_URL`       | `http://localhost:8080` | Public URL of your Rewind instance (used for bookmarklet and extensions) |
| `REWIND_ROLES`   | `web,download,ingest,encode,sfu,migrate` | Comma-separated roles for the unified `rewind` process |

## Database

| Variable            | Default    | Description       |
| ------------------- | ---------- | ----------------- |
| `POSTGRES_USER`     | `rewind`   | Database username |
| `POSTGRES_DB`       | `rewind`   | Database name     |
| `POSTGRES_PASSWORD` | (required) | Database password |

The `DATABASE_DSN` is constructed automatically from these values in Docker Compose. The `rewind` container runs migrations on boot.

## Transcription (whisper.cpp)

Rewind transcribes with [whisper.cpp](https://github.com/ggml-org/whisper.cpp) inside **`rewind-ml`**, not the ingest role. GGML weights are **not** in the image: install `WHISPER_MODEL` into `/models/whisper` (compose maps `./bin/models/whisper`) from [Models & processing](models.md). The ML worker will not download weights on its own. Ollama and the vision Python environment download into `./bin/runtime` on first container start.

| Variable            | Default            | Description |
| ------------------- | ------------------ | ----------- |
| `WHISPER_CMD`       | `whisper-cli`      | whisper.cpp binary |
| `WHISPER_MODEL`     | `large-v3-turbo`   | GGML id: `tiny`, `base`, `small`, `medium`, `large-v3`, `large-v3-turbo`, `small.en`, … |
| `WHISPER_MODEL_DIR` | `/models/whisper`  | Persistent cache for `ggml-*.bin` |
| `WHISPER_LANGUAGE`  | `en`               | ISO 639-1, or `auto` to detect |
| `WHISPER_TASK`      | `transcribe`       | `transcribe` or `translate` (English via `-tr`) |
| `WHISPER_DEVICE`    | `cpu`              | `cpu` or `cuda` (see GPU overlay) |

**Model trade-offs:**

| Model            | Speed        | Notes |
| ---------------- | ------------ | ----- |
| `tiny` / `base`  | Very fast    | Rough captions |
| `small`          | Moderate     | Good balance |
| `medium`         | Slower       | Better multilingual |
| `large-v3`       | Slow         | Best quality / translation |
| `large-v3-turbo` | Fast large   | Default — strong quality, much quicker |

Choose and test the model in **Models & processing**. Tune language, task, and device from **Admin → runtime settings**. Transcription is always on; `WHISPER_*` env vars are bootstrap defaults only.

## GPU Acceleration

Rewind uses CPU by default on x64 and ARM64. The optional CUDA image supports NVIDIA GPUs on x64. It uses CUDA 12.8. Install a compatible NVIDIA driver. On Linux, [configure the NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/install-guide.html) for Docker. On Windows, use Docker Desktop with the [WSL 2 backend](https://docs.docker.com/desktop/features/gpu/).

### Enable NVIDIA for machine learning

Finish active jobs first. If you use Start Rewind, choose **7 Acceleration** and enter `gpu`. The launcher checks GPU access before downloading the image. Keep using the launcher to start and update this installation.

For a manual Docker Compose installation, follow these steps.

1. Keep [hwaccel.ml.yml](../hwaccel.ml.yml) beside [docker-compose.yml](../docker-compose.yml). Both files ship in the ZIP.
2. Add `ML_IMAGE_SUFFIX=-cuda` to `.env`. Compose uses that suffix to select both the image and the `ml-cuda` service in `hwaccel.ml.yml` through `extends`. Leave `REWIND_VERSION` unchanged. For example, `latest` selects `latest-cuda` and `0.3.0` selects `0.3.0-cuda`.
3. Run `docker compose up -d rewind-ml` from the installation directory. Compose starts the storage helper as needed. Only the ML worker requests the GPU. The web server and export settings stay unchanged.

### Verify the device

For manual installations, run `docker compose exec rewind-ml nvidia-smi` to check that the worker sees the card. In **Models & processing**, scan hardware, select an installed model and run its inference test. Confirm that the result reports GPU use. A saved CPU preference can keep an individual model on CPU even when the worker has GPU access.

To return to CPU, choose `cpu` in the launcher or remove `ML_IMAGE_SUFFIX` from your manual installation's `.env` and rerun `docker compose up -d rewind-ml`. Change any model explicitly pinned to CUDA back to CPU. Model files stay in `./bin/models`.

Development builds use `ML_RUNTIME=runtime-cuda` and `make up`. The separate `docker-compose.gpu.yml` overlay also grants the web service GPU access for video encoding. You can leave that overlay out for published ML images.

## ML runtime

The ML image includes a pinned llama.cpp server for GGUF inference. See [Models & processing](models.md) for model choice, Qwen4, CPU and GPU support, catalogs and optional provider configuration.

The `rewind-ml` image does not bake Ollama or the vision Python environment. On first start the worker downloads them into `RUNTIME_DIR` (compose maps `./bin/runtime`). Later starts reuse the stamp files in that directory. Whisper.cpp itself stays in the image because there is no official CUDA `whisper-cli` tarball.

| Variable         | Default     | Description |
| ---------------- | ----------- | ----------- |
| `RUNTIME_DIR`    | `/runtime`  | Persistent dir for Ollama binaries and the vision venv |
| `OLLAMA_VERSION` | `0.33.2`    | GitHub release tag fetched on first start |

## Vision

The vision service runs inside `rewind-ml`. Compose sets `VISION_URL=http://rewind-ml:3003` on `rewind` and `http://127.0.0.1:3003` inside `rewind-ml`. Override `VISION_URL` only for non-compose deployments.

| Variable       | Default | Description |
| -------------- | ------- | ----------- |
| `VISION_URL`   | (compose) | Optional. HTTP endpoint for CLIP embeddings |
| `VISION_TOKEN` | (required) | Bearer for the vision HTTP API. Not `ENCRYPTION_KEY` |
| `DIARIZE_TOKEN` | (required) | Bearer for the diarization HTTP API. Not `ENCRYPTION_KEY` |
| `AUDIO_EVENTS_TOKEN` | (required) | Bearer for the sound-event HTTP API. Not `ENCRYPTION_KEY` |
| `VISION_DEVICE`| `cpu`   | `cpu` or `cuda` |

## Downloads and workers

Download, ingest, and encode workers run in-process inside `rewind`. Parallelism is an **admin runtime setting**, not Compose replica scaling.

| Setting | Where |
| ------- | ----- |
| Download workers | Admin → runtime settings (`downloads.workers`) |
| Ingest workers | Admin → runtime settings (`processing.ingest_workers`) |
| Asset generation workers | Admin → runtime settings (`processing.asset_workers`) |
| Ingest/asset FFmpeg threads | Admin → runtime settings (`processing.ffmpeg_threads`) |
| Encoder workers | Admin → runtime settings (`processing.encoder_workers`) |

`DOWNLOAD_WORKERS`, `INGEST_WORKERS`, `ASSET_WORKERS`, `FFMPEG_THREADS`, and `ENCODER_WORKERS` are optional bootstrap defaults used until an admin value is saved. Ingest publishes the archive file; asset workers generate preview, seek sprites, and waveform off that queue. Background FFmpeg never uses the GPU decoder and only one of those jobs runs at a time so the host player and YouTube keep NVDEC. Ingest/catchup transcription runs on CPU; CUDA Whisper is only for interactive caption jobs, and only one of those at a time.

## Storage Paths

Default paths (relative to project directory):

| Path                      | Contents                                      |
| ------------------------- | --------------------------------------------- |
| `./bin/spool`             | Temporary workspace for in-progress downloads |
| `./bin/download`          | Archived video files                          |
| `./bin/exports`           | Exported clips                                |
| `./bin/fonts`             | Downloaded Google Fonts (TTF) for titles/captions |
| `./bin/models/whisper`    | Whisper GGML weights                          |
| `./bin/models/gguf`       | GGUF files, projector, history and downloads |
| `./bin/model-secrets`     | Private provider credentials, mounted read-only |
| `./bin/model-catalog`     | Optional local catalog, mounted read-only |
| `./bin/models/ollama`     | Ollama model blobs                            |
| `./bin/models/vision`     | Vision/CLIP weights                           |
| `./bin/runtime`           | Ollama binaries + vision Python venv (first start) |
| `./bin/dev/postgres/data` | Database data                                 |

Change these by editing the volume mounts in `docker-compose.yml`. For large libraries, point them at a drive with plenty of space.

## Admin Settings

These are configured through the web UI at `/admin` after logging in as an admin.

| Setting              | Description                                                                                                                                                    |
| -------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Registration enabled | Allow new users to create accounts. Turns off when the first admin is created with the setup token. An admin can turn it back on. |
| Export storage limit | Maximum total size for exported clips (e.g., `10G`, `500M`). Oldest exports are cleaned up automatically when the limit is reached. Leave blank for unlimited. |
| Admin emails         | Comma-separated list of email addresses that are automatically granted admin access on registration                                                            |
| Runtime settings     | Worker counts, Whisper, vision, and model options applied live without restarting Compose                                      |
| Curse word filter    | Admin → Processing & exports. Choose the speech filter level and edit individual words. See [YouTube speech filtering](#youtube-speech-filtering).     |

### YouTube speech filtering

When enabled, Rewind covers strong profanity and slurs in timed speech and masks matching subtitles. The English word groups are editorial defaults. Choose the level in **Admin → Processing & exports** or override it in **Stitch → Word censor**.

| Coverage | Settings |
| --- | --- |
| Strong profanity and slurs | Leave both optional groups off. |
| Also cover moderate language and abbreviations such as “shit” and “WTF” | Turn on **Include moderate words and abbreviations** (`censor.moderate`). |
| Also cover mild words such as “hell” and “damn” | Turn on **Include mild and moderate words** (`censor.mild`). This includes the moderate group even if its switch is off. |

Adding a word enables it individually. Removing it takes precedence over all groups. Cut's match filters only change timeline markers. Existing files stay unchanged. Re-render to apply changes, and check any missing word times before publishing. Use silence or a bleep when the original word needs to be unintelligible.

[YouTube’s ad guidelines](https://support.google.com/youtube/answer/6162278?hl=en) treat spoken language, titles and thumbnails differently. Moderate speech can earn ads, but profanity in most sentences can limit them. Review titles, thumbnail text, other on-screen text and hateful context separately. [YouTube’s July 2025 update](https://support.google.com/youtube/answer/9725604?hl=en) allows ad eligibility even with strong language in the first seven seconds. Rewind uses the same filter throughout. Filtering does not guarantee monetization.

## Extensions

| Variable                       | Default | Description                                                  |
| ------------------------------ | ------- | ------------------------------------------------------------ |
| `EXTENSION_ALLOWED_CLIENT_IDS` | (empty) | Comma-separated list of allowed browser extension client IDs |

See [Browser Extension](browser-extension.md) for setup instructions.

## SponsorBlock

SponsorBlock segment fetching is enabled by default for YouTube videos. Segments appear as markers with an **SB** badge and are automatically skipped during playback.

To disable auto-skip, set `videoPlayer.autoSkipSponsors = false` in your browser's localStorage.

## Deployment Notes

### Local network

Run `docker compose up -d` and access via `http://<your-ip>:8080` from any device on your network.

### Internet access

Create the admin account with the setup token from `docker compose logs rewind` before the service is reachable from the internet. Registration turns off once that admin exists.

Put Rewind behind a reverse proxy with HTTPS. Recommended options:

- [Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/) (easiest, no port forwarding needed)
- [Caddy](https://caddyserver.com/) (automatic HTTPS)
- [Nginx](https://nginx.org/)
- [Traefik](https://traefik.io/)

WebRTC media uses UDP `40000-40100` on the `rewind` service. Forward that range if remote hosts need to publish camera/mic.

### Installation data

Keep your existing `.env` and data directories when you update Rewind. The default Compose setup stores recordings in `./bin/download` and [Creative uploads](creative.md#storage-and-dependencies) in `./bin/exports/.creative`. If you selected a different recording folder, keep that drive connected.

The `ENCRYPTION_KEY` is critical. If you lose it, encrypted data (cookies, tokens) cannot be recovered.

## Verified upload cleanup

Set `REWIND_CLEAN_VERIFIED_UPLOADS=true` to enable the Linux encoder's daily sweep at 03:00 UTC. It is off by default. Restart the encoder after changing it.

The sweep removes only local Stitch MP4s uploaded more than 14 days ago. It checks YouTube using the channel owner's credentials and requires a public, processed, successful upload with matching file size. It skips changed files, additional hard links, scheduled releases, holds, calendar links and project or job references. Missing videos and verification failures keep the file. Source media, posters, projects, upload history and YouTube videos are preserved. YouTube transcodes uploads, so keep independent backups if you need the original export.

The worker stages files in the same directory with a `.rewind-retiring` suffix until the database commits. If interrupted, the next sweep checks the durable records before restoring or removing staged files. Leave these files in place for recovery.
