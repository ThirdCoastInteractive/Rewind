# Getting Started

Run Rewind on your computer and open it in your browser. Keep Docker running whenever you want Rewind to download videos, prepare transcripts, or run scheduled work.

## Requirements

- [Docker Desktop](https://www.docker.com/products/docker-desktop/) (includes Docker Compose)
- Enough disk space for your video library (videos are stored at original quality)

## Guided setup

1. Install Docker Desktop, open it, and wait for it to say the engine is running. If Docker asks to install or update WSL, complete that step and restart Windows if prompted.
2. Open [Rewind releases](https://github.com/ThirdCoastInteractive/Rewind/releases) and download **Source code (zip)**. Extract the entire archive. Keep the extracted folder somewhere you can find again.
3. On Windows x64, double-click **Start Rewind.cmd**. On Linux x64 run `bash scripts/start-rewind.sh` in the folder. Choose a dedicated permanent recordings folder. Enter a media limit in GB. Press Enter for the suggested answers. Leave the window open while Docker downloads Rewind.
4. Keep the setup window off stream. When your browser opens, copy the **Setup code** from the Rewind Setup window into the form. Enter your username, email and password. This first account manages your installation.
5. Bookmark Home. You can [make a clip yourself](#archive-your-first-video), [connect your agent](mcp.md) or both. For speech search and transcript-based clipping, [install transcription](#install-transcription).

The launcher opens the browser on this computer. Keep the extracted folder and any external recording drive connected. Run the same launcher next time and press Enter to start.

### Maintenance

Use **Stop** to shut down Rewind and **Start** to reopen it. **Check updates** compares your local images with the configured versions. Finish active captures and exports before choosing **Update**. The launcher downloads the configured images and starts Rewind with your existing settings. A pinned version stays pinned. Update leaves the launcher and Compose files in place.

If startup fails, choose **5 Diagnose** to check Docker, disk space and service status.

**7 Acceleration** is optional. Start once on CPU, then finish current jobs before changing processing options. On Windows or Linux x64 with an NVIDIA GPU, choose `gpu` in the launcher. Rewind checks whether Docker can see the card before starting the larger CUDA download. After startup, test the selected model in Settings. Confirm the test reports GPU use. For manual installations, see [GPU acceleration](configuration.md#gpu-acceleration).

Choose `cpu` in the same menu to return to standard processing. If the CUDA image cannot start, the launcher retries with standard processing. If you explicitly selected CUDA in model settings, switch that setting back to CPU too. Rewind keeps the hardware selection on this computer.

**Media limit** controls the combined size of files in your recordings, download staging and export folders. Choose a dedicated folder since all regular files there count. Rewind checks the limit before uploads and watches ongoing downloads and exports. External encoders and downloads may write additional data between checks. The limit never deletes recordings or frees disk space. The database and optional model downloads need additional space.

To change the limit, finish live work and choose **6 Media limit** in the launcher. Enter a whole number of GB, or zero to disable the limit. Existing installations without a limit keep their previous behavior. If a job stops at the limit, increase it or free space and retry. Resumable uploads keep their committed bytes.

### If setup stops

| What you see | What to do |
| --- | --- |
| The launcher is missing or files cannot be found | Extract the entire ZIP, then open the folder that contains **Start Rewind.cmd** and **scripts**. |
| Waiting for Docker | Open Docker Desktop and finish its setup prompts. Rewind checks again for two minutes. You can restart the launcher afterward. |
| The browser did not open or the bookmark fails | Copy the address printed after **Open Rewind at**. A new installation chooses another local port if 8080 is busy. |
| You closed the window before creating your account | Run the same launcher again to see your setup code. Keep this code private. |
| The address is busy on a later launch | Close the other app using that address and run the launcher again. Rewind keeps your saved settings. |
| A video is ready but speech search is empty | [Install transcription](#install-transcription) and check Downloads for processing progress. |
| Docker cannot mount the folder | Connect the drive, give Docker Desktop access to the folder and try again. On Linux ensure the containers' user (UID 1000) can write to the storage folders. |
| Image download or startup failed | Check Docker Desktop disk space and the connection. Restart the launcher to retry. Use Diagnose to see service status. |

Launcher users can skip the manual Docker Compose steps and go to [their first video](#archive-your-first-video).

## Architecture

Three services stay running after setup:

| Service | Role |
| ------- | ---- |
| `postgres` | PostgreSQL 17 with pgvector |
| `rewind` | Web UI, download/ingest/encode workers, WebRTC SFU, and migrations |
| `rewind-ml` | Whisper transcription, Ollama context windows, and vision |

Administrators can change worker counts in the app. See [Service architecture](service-architecture/README.md) for process diagrams.

## Manual installation

### 1. Clone the repository

```bash
git clone https://github.com/ThirdCoastInteractive/Rewind.git
cd Rewind
```

### 2. Create your environment file

```bash
cp .env.example .env
```

`docker-compose.yml` is the install file. You do not copy another compose file.

Open `.env` and set these required values. `openssl rand -hex 32` prints a secret.

| Variable             | Description                                                    |
| -------------------- | -------------------------------------------------------------- |
| `POSTGRES_PASSWORD`  | Password for the database                                      |
| `SESSION_SECRET`     | Random string for signing session cookies                      |
| `ENCRYPTION_KEY`     | 32-byte hex key                                                |
| `VISION_TOKEN`       | Bearer for the vision API. A different secret from the key     |
| `DIARIZE_TOKEN`      | Bearer for speaker diarization. A different secret from the key |
| `AUDIO_EVENTS_TOKEN` | Bearer for sound-event analysis. A different secret from the key |

Rewind will not start if those are empty, if they are the old published placeholders (`change-me-please`, 64 zeroes), or if a service token is a copy of `ENCRYPTION_KEY`.

See [Configuration](configuration.md) for the full list.

### 3. Start the stack

```bash
docker compose up -d
```

This pulls the published images and starts all services. First startup takes a minute or two while the database is initialized. The `rewind` container runs migrations on boot.

Pin a release with `REWIND_VERSION=0.1.0` in `.env`. The git tag is `v0.1.0`. The image tag on GHCR has no `v`. `REWIND_VERSION=v0.1.0` returns 404. Leave the variable unset to follow `latest`.

`make up` is for a development checkout. It rebuilds images from source and needs make, Python, and a buildx builder.

### 4. Open the web UI

Visit **http://localhost:8080** in your browser.

You can change the port by setting `WEBSERVER_PORT` in your `.env` file.

### 5. Create the admin account

The `rewind` logs print a setup token on the line that starts with `REWIND SETUP TOKEN`. It is printed again after a restart until you use it:

```bash
docker compose logs rewind
```

Open **http://localhost:8080/register**, enter that token, and create your account. That account is the admin. Registration turns off after it is created. Create the account before you expose the service. An admin can turn registration back on later in the admin settings.

## Install transcription

You can skip model setup and edit manually. **Setup** shows resources visible to the containers. Choose **Lightweight** for manual work, **Recommended** for transcription or **Advanced** for additional analysis. A host GPU might be unavailable inside Docker. Keep CPU processing selected if your test fails with acceleration.

Open [Models & processing](models.md) at `/models`, choose **Scan hardware**, then review recommendations for your tasks. For transcription, choose a Whisper model. Consider `base` for a smaller download or `large-v3-turbo` on a machine with more memory. See the upstream [model sizes](https://github.com/ggml-org/whisper.cpp/blob/master/models/README.md#available-models) and [approximate memory requirements](https://github.com/ggml-org/whisper.cpp#memory-usage). Click **Install**, watch progress, then **Test** and select the tested model for **Transcription**. Until a selected Whisper model is installed, transcription jobs wait on the **Jobs** page as `waiting_model`.

A completed installation leaves inference unchecked. Run **Test** on the installed row after an update, replacement or failed check. The processing worker uses a short sample to exercise the model. An assistant also needs a model with tool support. If an installation is interrupted, confirm free disk space, start Docker and check **Downloads** for the resume or retry action. See how to [choose a Qwen4 download](models.md#choose-a-qwen4-download) and [change the default assistant](models.md#choose-a-model).

On its first start `rewind-ml` also downloads about 1.4 GB of Ollama runtime into `./bin/runtime`.

## Archive your first video

1. On **Home**, paste a link to one video and click **Archive**, or select **Upload** to add your own recording. A channel or playlist link can queue many downloads.
2. Check **Downloads** for progress. Open the finished recording in your library.
3. Choose **Open in Cut**, set the start and end of the moment you want, then save the clip. You can assemble saved clips in **Stitch**.

If you would rather have an agent find the highlights, [connect it to Rewind](mcp.md). It can search and draft clips while you review them in the browser.

## Useful commands

```bash
# View logs from all services
docker compose logs -f

# Stop all services
docker compose down

# Check service status
docker compose ps

# Pull a newer published image and restart
docker compose pull
docker compose up -d

# Apply migrations only
docker compose run --rm rewind migrate
```

## Next steps

- [Documentation index](README.md)
- [Examples](examples.md) — what to do after the first video is in the library
- [Configuration](configuration.md) — environment variables, Whisper, GPU, storage
- [Library](library.md) — videos, channels, creators, follows
- [Clipping](clipping.md) — start an assignment and review edits
- [Workflow migration](editorial-migration.md) — bring existing projects and preferences into Clipping
- [Installation tests](installation-verification.md) — verify startup, restarts and upgrades in a disposable copy
- [Wiki](wiki.md) — vault pages and topics
- [Show notes](show-notes.md) — rundowns and live output
- [MCP](mcp.md) — connect an agent to the archive
- [Keyboard shortcuts](keyboard-shortcuts.md)
- [Browser extension](browser-extension.md)
