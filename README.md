# Rewind

**Your personal video archive.** Save videos from YouTube, Vimeo, X, and [hundreds of other sites](https://github.com/yt-dlp/yt-dlp/blob/master/supportedsites.md) to your own server. Search transcripts, cut clips, stitch compilations, and never worry about a video disappearing from the internet again.

## Start Rewind

1. Install [Docker Desktop](https://www.docker.com/products/docker-desktop/), open it and let it finish setting up.
2. [Download Rewind](https://github.com/ThirdCoastInteractive/Rewind/releases/latest). Under **Assets**, choose **Source code (zip)**. Extract the entire ZIP into a permanent folder.
3. Double-click **Start Rewind.cmd** on Windows. On Linux run `bash scripts/start-rewind.sh`. Choose a recordings folder or press Enter for the default. Keep the setup window off stream while Docker downloads Rewind.
4. In the browser, paste the **Setup code** from that window and create your administrator account. Bookmark the page after you sign in.

**Make your first clip.** On Home, upload a recording or paste one video link and click **Archive**. Open [Clipping](docs/clipping.md), choose the finished recording and start an assignment for complete stories, Shorts or both. Review moments, edit in Stitch and check the title and cover before approving. For searchable speech, [set up transcription](docs/getting-started.md#install-transcription).

**Bring your own agent.** Choose **Connect an agent** on Home or open **Settings → Connections**. [Copy the connection details and try a first request](docs/mcp.md). You can use Rewind without an agent.

Keep Docker Desktop running and keep the extracted folder. Open the same launcher to start, stop or update Rewind. See [Getting started](docs/getting-started.md) for setup and troubleshooting.

**Docs:** [Getting started](docs/getting-started.md) · [Examples](docs/examples.md) · [Library](docs/library.md) · [Clipping wiki](docs/clipping.md) · [Wiki](docs/wiki.md) · [Show notes](docs/show-notes.md) · [MCP](docs/mcp.md) · [Full index](docs/README.md)

## What you can do

Worked steps for each of these are in [Examples](docs/examples.md).

- **Keep a video.** Paste a URL on Home, or drop a file you already have on Upload. A channel or playlist URL skips files you already have. The browser extension queues the page you are on.
- **Find a sentence.** Search the library, or type in the watch-page transcript and click the line.
- **Cut it, then compile it.** Set an in and out in Cut. Assemble clips, titles, and overlays in Stitch and export a revision.
- **Keep up with a channel.** A follow scans on a schedule. Creators group one person's channels across sites.
- **Look across the archive.** Network maps links between channels. The channel analyzer reads a stored rollup. Scenes searches indexed frames by a description or a reference image. Investigate reads comment patterns already in the archive. People names who appears in a video.
- **Direct a show.** Show notes are a Markdown rundown. The public program page is an OBS browser source.
- **Let an agent clip.** Connect an agent in Settings and give it a specific assignment. The agent can read your preferences, select moments, edit and submit work for review. A second agent can resume from saved checkpoints. You decide when to publish.

## Screenshots

### Home

Paste a URL to start archiving. Recent downloads appear below for quick access.

![Home](screenshots/readme/home.png)

### Upload

Drop a video file you already have. It joins the same archive as a downloaded URL.

![Upload a local file](screenshots/readme/upload.png)

### Library

Mine shows videos you explicitly archive or save. Shared lets signed-in users browse and reuse the local archive. Search, filters, and sorting help find a source without changing its owner.

![Video archive grid](screenshots/readme/videos.png)

### Watch

Play a video with a synced, searchable transcript. Click any line to jump to that moment.

![Video detail view](screenshots/readme/video-detail.png)

![Transcript search](screenshots/readme/video-detail-search.png)

Context windows can chapter a transcript and flag nested shorts. This fixture shows the Context workspace before analysis has been run.

![Context windows](screenshots/readme/video-detail-context.png)

### Cut

Trim a single video on a zoomable timeline. Align with subtitles, stack color filters, add crop variants, and export.

![Clip editor overview](screenshots/readme/cut-editor.png)

![Filters and crops](screenshots/readme/cut-editor-filters.png)

### Stitch

Assemble clips, title cards, and overlays into a multi-source project. Export an explicit revision.

![Stitch library](screenshots/readme/stitch.png)

![Stitch editor](screenshots/readme/stitch-editor.png)

### Wiki

A local vault over the archive: creators, channels, clipping notes, and topics, connected with wikilinks.

![Wiki](screenshots/readme/wiki.png)

### Creators and channels

Browse uploaders and grouped creators in one directory. Group a person's channels across platforms, inspect members, and follow sources.

![Creators](screenshots/readme/creators.png)

![Creator page](screenshots/readme/creator-view.png)

### People

Name the people who appear in the archive. A portrait shows when a representative face is saved. Open a person to see their videos and the evidence tied to them.

![People](screenshots/readme/people.png)

![A person page](screenshots/readme/person.png)

### Studio and Shows

Browse saved clips, copy shared creative work before editing, and create exports in your own library. Shows bring the run of show, sources, and production roles together.

![Clip library](screenshots/readme/clips.png)

![Show workspace](screenshots/readme/show-notes-editor.png)

### Follows

Watch a channel for new uploads on a schedule.

![Follows](screenshots/readme/follows.png)

### Network

A live graph of outlinks, mentions, comments, and wiki links between archived channels. Same-creator channels cluster together.

![Network graph](screenshots/readme/network.png)

### Scenes

Describe a frame, or give a reference image, and search videos that have a scene index. Spoken search stays on Videos.

![Scenes](screenshots/readme/visual.png)

### Channel analyzer

Pick an archived channel and read its stored rollup. This list is the picker. Opening a channel shows pace and reach for that channel or the whole creator.

![Channel analyzer](screenshots/readme/analyzer.png)

### Investigate

Search commenters already in the archive, pin a watchlist, and read flags and campaigns. It observes. It does not moderate, and a score is not an identity.

![Investigate](screenshots/readme/investigate.png)

### Jobs

Open Activity → Downloads for download progress and retries. Administrators use Activity → Processing for ingest and analysis queues; personal export history is under Exports.

![Jobs dashboard](screenshots/readme/jobs.png)

### Settings

Configure cookies for age-restricted downloads, interface preferences, and MCP API tokens. Every shortcut can be rebound, including the hardware keys.

![Settings](screenshots/readme/settings.png)

![Keybindings](screenshots/readme/keybindings.png)

### Agents

Agents lists MCP sessions and completed assistant runs. Idle means Rewind is not in a tool call. The assistant opens from any page and answers from the archive.

![Agents](screenshots/readme/agents.png)

![Assistant](screenshots/readme/assistant.png)

### Admin

Storage metrics, archives-per-day, sources, and worker health.

![Admin dashboard](screenshots/readme/admin.png)

### Appearance

Four palettes each support light and dark modes. Mono dark is the default presentation below; appearance is saved per account.

| Palette | Dark | Light |
| --- | --- | --- |
| Mono | ![Mono dark](screenshots/readme/theme-mono-dark.png) | ![Mono light](screenshots/readme/theme-mono-light.png) |
| Federal | ![Federal dark](screenshots/readme/theme-federal-dark.png) | ![Federal light](screenshots/readme/theme-federal-light.png) |
| Amber | ![Amber dark](screenshots/readme/theme-amber-dark.png) | ![Amber light](screenshots/readme/theme-amber-light.png) |
| Ultraviolet | ![Ultraviolet dark](screenshots/readme/theme-ultraviolet-dark.png) | ![Ultraviolet light](screenshots/readme/theme-ultraviolet-light.png) |

Capture scripts require the isolated media fixture and write build, route, viewport, theme, and file hashes to their manifests. See [media capture](docs/media-capture.md) for reproduction and validation.

### UI demos

These recordings use the same curated fixture and current interface as the screenshots.

| Workflow | WebM | MP4 |
| --- | --- | --- |
| Library to Clips | [Watch](screenshots/tweet/library-navigation.webm) | [Watch](screenshots/tweet/library-navigation.mp4) |
| Cut playback | [Watch](screenshots/tweet/cut-playback.webm) | [Watch](screenshots/tweet/cut-playback.mp4) |
| Eight appearance modes | [Watch](screenshots/tweet/theme-gallery.webm) | [Watch](screenshots/tweet/theme-gallery.mp4) |
| Network inspector | [Watch](screenshots/tweet/network.webm) | [Watch](screenshots/tweet/network.mp4) |

## Features

- **Video archival** — YouTube, Vimeo, X, and [hundreds of other sites](https://github.com/yt-dlp/yt-dlp/blob/master/supportedsites.md) via [yt-dlp](https://github.com/yt-dlp/yt-dlp)
- **Upload** — add a local video file to the same archive
- **Channel and playlist ingest** — batch-archive a channel or playlist; already-saved videos are skipped
- **Follows** — scan a channel on a schedule and queue new uploads
- **Automatic transcription** — [whisper.cpp](https://github.com/ggml-org/whisper.cpp) generates searchable captions (install GGML weights from Admin; they persist across rebuilds)
- **Context windows** — local chapters and nested shorts from the transcript
- **Transcript search** — find a word across the library and jump to that moment
- **Cut editor** — in/out on a zoomable timeline, FFmpeg color filters, crop presets, export
- **Stitch** — multi-source timeline with title cards, overlays, captions, and revisioned export
- **Wiki** — nested vault pages and wikilinks over creators, channels, clipping notes, and topics
- **Creators** — group a person's channels across platforms; confirm suggested links
- **People** — name who appears in a video and open the videos they are in
- **Network graph** — outlinks, mentions, comments, and vault edges
- **Show notes** — collaborative Markdown rundowns and live program output for OBS
- **MCP** — point Claude, Cursor, or similar at `/mcp` to search, clip, and stitch from an agent
- **Agents** — MCP sessions and completed assistant runs
- **Assistant** — ask about the archive from any page
- **Browser extension** — queue a page, or archive a live tab, from Chrome or Firefox
- **SponsorBlock** — auto-skip sponsor segments on YouTube with on-screen notifications
- **Markers and comments** — timestamped markers; imported comments with clickable timestamps
- **Visual search** — find scenes by description or a reference image after optional indexing
- **Admin dashboard** — storage, archives-per-day, users, exports, asset health
- **Customizable keybindings** — rebind every shortcut, including hardware keys (F14–F24)
- **Fully self-hosted** — Docker, local storage, no external accounts required

## Quick Start

See [Start Rewind](#start-rewind) or [manual Docker Compose setup](docs/getting-started.md#manual-installation).

Upgrading an existing install? Read the [upgrade instructions](docs/configuration.md#upgrading-from-02x) before replacing your running images.


### Development

`make up` in this checkout builds from `docker-compose.dev.yml` and needs make, Python, and a buildx builder. The dev web here is http://localhost:9115. Installing Rewind uses `docker compose up -d` above.

## Configuration

Set startup credentials and connection options in `.env`. Configure worker counts and models in Admin after startup. See [configuration.md](docs/configuration.md) and [.env.example](.env.example) for the full list.

### Transcription (whisper.cpp)

Every video is transcribed with [whisper.cpp](https://github.com/ggml-org/whisper.cpp) inside **`rewind-ml`**. Install GGML weights (`ggml-*.bin`) into `./bin/models/whisper` from Admin runtime settings; they are reused across container rebuilds. The ML worker will not download weights on its own.

| Variable           | Default          | Description |
| ------------------ | ---------------- | ----------- |
| `WHISPER_MODEL`    | `large-v3-turbo` | `tiny`, `base`, `small`, `medium`, `large-v3`, `large-v3-turbo`, … |
| `WHISPER_LANGUAGE` | `en`             | ISO code, or `auto` |
| `WHISPER_TASK`     | `transcribe`     | `translate` forces English output (`-tr`) |
| `ML_IMAGE_SUFFIX`  | empty            | Set `-cuda` to use the NVIDIA ML image on x64 |

### GPU acceleration (optional)

Rewind uses CPU by default. On a Windows or Linux x64 machine with NVIDIA support in Docker, choose **7 Acceleration** in Start Rewind, then enter `gpu`. Choose `cpu` to switch back.

For manual Docker Compose installations, keep [hwaccel.ml.yml](hwaccel.ml.yml) beside `docker-compose.yml`. Set `ML_IMAGE_SUFFIX=-cuda` in `.env` and run `docker compose up -d rewind-ml`. This selects the CUDA image and gives the ML worker access to the GPU. [Verify acceleration](docs/configuration.md#gpu-acceleration) in Models & processing.

### Storage

By default, Rewind stores files in subdirectories of the project folder:

| Path                      | Contents                          |
| ------------------------- | --------------------------------- |
| `./bin/spool`             | Temporary workspace for downloads |
| `./bin/download`          | Archived video files              |
| `./bin/exports`           | Exported clips                    |
| `./bin/runtime`           | Ollama + vision Python (first start) |
| `./bin/dev/postgres/data` | Database data                     |

You can change these paths in `docker-compose.yml`. For large libraries, point them at a drive with plenty of space.

## Deployment

- **Home / local network** — `docker compose up -d`, create the admin account with the setup token from `docker compose logs rewind`, then open `http://localhost:8080`
- **Expose to the internet** — create that admin account first. Registration is open to whoever has the setup token until the admin exists, and the token is in the container logs. After the admin exists, registration is off. Then put Rewind behind a reverse proxy with HTTPS. Good options: [Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/), [Caddy](https://caddyserver.com/), [Nginx](https://nginx.org/), or [Traefik](https://traefik.io/)

## Browser extension

Save videos to Rewind with one click from your browser. On a live tab, the extension can also start an in-progress archive.

Download it from **Settings → Extension** in the web UI. Details: [browser-extension.md](docs/browser-extension.md).

## How it works

Rewind is three Docker Compose services:

| Service      | What it does                                                                 |
| ------------ | ---------------------------------------------------------------------------- |
| `postgres`   | Metadata, transcripts, job state (PostgreSQL 17 + pgvector)                  |
| `rewind`     | Web UI, download/ingest/encode workers, WebRTC SFU, and migrations           |
| `rewind-ml`  | Whisper transcription, Ollama context windows, and visual search (optional GPU) |

Download/ingest/encode parallelism is an admin runtime setting, not Compose replica counts. Transcription and vision run in `rewind-ml`.

## Roadmap

- [x] Playlist and channel archival
- [x] Scheduled/recurring downloads (channel follows)
- [x] Collections and tagging
- [x] Bulk tag selected videos (bulk delete omitted on purpose; bulk export still TBD)
- [x] Stitch multi-source editor
- [x] Wiki vault and canonical topics
- [x] MCP clipping into Stitch
- [x] Four theme palettes with light and dark modes
- [ ] Custom accent colors
- [ ] Bulk export from the library grid
- [ ] Richer live directing (multi-host webcam, shader library)

## Contributing

Contributions are welcome. The project uses Go, PostgreSQL, [templ](https://templ.guide/) for HTML templates, and [sqlc](https://sqlc.dev/) for type-safe SQL.

```bash
# Install tools
go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest
go install github.com/a-h/templ/cmd/templ@latest
pnpm install

# Regenerate after changes to .templ or .sql files
make generate

# Run tests
make test
```

## License

[MIT](LICENSE)
