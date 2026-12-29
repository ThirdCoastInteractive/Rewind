# Service architecture

This audit of the Rewind checkout on 2026-11-07 follows data through each processing stage. Each page identifies the relevant functions, commands, files, tables and queues.

Postgres is the queue. Disk is not a message bus. `rewind` is one process with roles `web`, `download`, `ingest`, `encode`, `alignment`, `sfu`, and `migrate` (`pkg/rewindapp/run.go`). `rewind-ml` is the only process that runs Whisper, Ollama, and the sidecars. Worker counts are admin settings, not Compose replicas.

## Byte path

```mermaid
flowchart TB
  subgraph doors [How a link gets in]
    Web[Web archive form]
    Ext["POST /api/extension/archive"]
    MCP[MCP and in-app agent]
    Watch[Channel watch and catalog crawl]
  end

  subgraph rewind [rewind process]
    DJ[download_jobs]
    YT[yt-dlp into /spool/job-id]
    IJ[ingest_jobs]
    Move["/downloads/video-id/"]
    EJ[clip_exports and stitch_jobs]
    FF[ffmpeg]
    AL[alignment role]
  end

  subgraph ml [rewind-ml]
    TR[transcribe]
    Later[align_words and the other kinds]
  end

  Disk["./bin/download"]
  Exp["./bin/exports"]

  Web --> DJ
  Ext --> DJ
  MCP --> DJ
  Watch --> DJ
  DJ --> YT --> IJ --> Move --> Disk
  Move -->|"transcribe only if no speech was stored"| TR
  TR --> Later
  Disk --> EJ --> FF --> Exp
  AL --> Later
```

## Pages

| Page | What it covers |
| --- | --- |
| [Word timing](00-word-timing.md) | Why a second and third pass still exist after ingest transcription |
| [Link to yt-dlp](01-link-to-ytdlp.md) | URL doors, `download_jobs`, the yt-dlp argv, spool files |
| [Ingest and assets](02-ingest-assets.md) | Probe, remux, move, derived assets, jobs ingest enqueues |
| [Processing](03-ml-processing.md) | Every `ml_jobs` kind, sidecar, and what it reads and writes |
| [Editing](04-editing.md) | Stitch, cut, captions, thumbnails, preview, alignment jobs |
| [Export and publish](05-export-publish.md) | Clip and stitch encode, censor audio, YouTube upload |
| [Playback, live, storage](06-playback-live-storage.md) | HTTP byte routes, disk mounts, SFU, NOTIFY channels |

All seven pages are in this directory.

The wiki architecture page still lists default roles as `web,download,ingest,encode,sfu,migrate`. The code default is `web,download,ingest,encode,alignment,sfu,migrate` (`pkg/rewindapp/run.go`). The wiki also says ingest always enqueues `transcribe`. Ingest enqueues that job only when no speech was stored (`internal/ingest/jobs.go`). A sidecar caption counts as speech even with no word times.

## Disk

| Env | Container | Host bind |
| --- | --- | --- |
| `SPOOL_DIR` | `/spool` | `./bin/spool` |
| `DOWNLOADS_DIR` | `/downloads` | `./bin/download` |
| `EXPORTS_DIR` | `/exports` | `./bin/exports` |

`rewind-ml` mounts `./bin/download` and `./bin/exports`. It does not mount the spool. Model weights are under `./bin/models/` inside the ML container. Details and the HTTP routes that read these files are in [Playback, live, storage](06-playback-live-storage.md).
