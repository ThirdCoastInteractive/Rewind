# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
ARG TARGETARCH

WORKDIR /app

# This stage does not COPY vendor/, so apply the SDK patch to a local copy.
RUN apk add --no-cache patch unzip

# Copy go mod files first for better layer caching
COPY go.mod go.sum* ./
RUN --mount=type=cache,id=rewind-go-mod,target=/go/pkg/mod,sharing=locked go mod download

# cmd/web and cmd/show-note-workspace, plus the cmd trees they import.
# extensions is embedded by internal/extensionpack, which cmd/web serves.
COPY cmd/web ./cmd/web
# Check source templates on the build platform before cross-compiling the server.
RUN --mount=type=cache,id=rewind-go-mod,target=/go/pkg/mod,sharing=locked --mount=type=cache,id=rewind-go-build,target=/root/.cache/go-build \
    go test -count=1 ./cmd/web/internal/templcheck
COPY cmd/show-note-workspace ./cmd/show-note-workspace
COPY pkg ./pkg
COPY internal ./internal
COPY extensions ./extensions
COPY static ./static
COPY patches/go-sdk-v1.7.0-streamable.patch /tmp/go-sdk-v1.7.0-streamable.patch

# Start with the module archive so a warm cache cannot retain a previous patch.
RUN --mount=type=cache,id=rewind-go-mod,target=/go/pkg/mod,sharing=locked --mount=type=cache,id=rewind-go-build,target=/root/.cache/go-build \
    set -eux; \
    go mod download; \
    sdk=github.com/modelcontextprotocol/go-sdk; \
    version="$(go list -mod=mod -m -f '{{.Version}}' "$sdk")"; \
    unzip -q "$(go env GOMODCACHE)/cache/download/$sdk/@v/$version.zip" -d /tmp/rewind-go-sdk; \
    mod="/tmp/rewind-go-sdk/$sdk@$version"; \
    patch -d "$mod" -p1 --forward --batch -i /tmp/go-sdk-v1.7.0-streamable.patch; \
    go mod edit "-replace=$sdk=$mod"; \
    export GOOS=linux GOARCH=$TARGETARCH CGO_ENABLED=0; \
    go build -o rewind ./cmd/web && \
    go build -o show-note-workspace ./cmd/show-note-workspace

# FFmpeg 7 schedules decode, filtering and encode concurrently inside the
# worker. Use the distribution build for both NVENC and software exports.
FROM debian:13-slim

LABEL org.opencontainers.image.source="https://github.com/ThirdCoastInteractive/Rewind"
LABEL org.opencontainers.image.description="Rewind"
LABEL org.opencontainers.image.licenses="MIT"

RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt,sharing=locked \
    apt-get update && \
    apt-get install -y --no-install-recommends \
        ca-certificates ffmpeg curl unzip git python3 python3-venv python3-pip && \
    rm -rf /var/lib/apt/lists/*

RUN curl -fSL https://deno.land/install.sh -o /tmp/install_deno.sh
RUN sh /tmp/install_deno.sh && mv /root/.deno/bin/deno /usr/local/bin/deno

# Pin yt-dlp source to the verified commit in docker/ytdlp/revision.txt.
# curl-cffi is required because pkg/ytdlp passes --impersonate chrome.
COPY docker/ytdlp/revision.txt /tmp/ytdlp-revision
RUN --mount=type=cache,target=/root/.cache/pip \
    set -eux; \
    revision="$(tr -d '\r\n' < /tmp/ytdlp-revision)"; \
    test "${#revision}" -eq 40; \
    python3 -m venv /opt/ytdlp; \
    /opt/ytdlp/bin/pip install --upgrade pip; \
    /opt/ytdlp/bin/pip install \
        "yt-dlp[default,curl-cffi] @ git+https://github.com/yt-dlp/yt-dlp.git@${revision}"; \
    /opt/ytdlp/bin/yt-dlp --version; \
    /opt/ytdlp/bin/yt-dlp --list-impersonate-targets | grep -qi chrome

# Create non-root user (Debian syntax) before the patch so a patch edit
# does not recreate the user or the data directories.
RUN groupadd -g 1000 appuser && \
    useradd -u 1000 -g appuser -m -s /bin/bash appuser

WORKDIR /app

RUN mkdir -p /spool/downloads /downloads /exports /fonts /audio && \
    chown -R appuser:appuser /spool /downloads /exports /fonts /audio

# A rejected apply fails the build. This layer does not reinstall yt-dlp.
# Full extractor and segment fixtures run only via make test-ytdlp-segments.
COPY docker/ytdlp/rewind.patch /tmp/rewind.patch
COPY docker/ytdlp/install_segment_capture.py /tmp/ytdlp-segments/install_segment_capture.py
COPY docker/ytdlp/segment_capture.py /tmp/ytdlp-segments/segment_capture.py
COPY docker/ytdlp/segment_manifest.py /tmp/ytdlp-segments/segment_manifest.py
COPY docker/ytdlp/local_ranges.py /tmp/ytdlp-segments/local_ranges.py
COPY docker/ytdlp/inspect_local_ranges.py /opt/ytdlp/inspect_local_ranges.py
COPY docker/ytdlp/fourthwall.py /tmp/ytdlp-plugins/fourthwall.py
RUN set -eux; \
    site="$(/opt/ytdlp/bin/python -c 'import pathlib, yt_dlp; print(pathlib.Path(yt_dlp.__file__).parent.parent)')"; \
    git -C "$site" apply --check /tmp/rewind.patch; \
    git -C "$site" apply /tmp/rewind.patch; \
    find "$site" -name '*.pyc' -delete; \
    /opt/ytdlp/bin/python /tmp/ytdlp-segments/install_segment_capture.py --package-dir "$site/yt_dlp" --source-dir /tmp/ytdlp-segments; \
    plugin="$site/yt_dlp_plugins/extractor"; \
    mkdir -p "$plugin"; \
    cp /tmp/ytdlp-plugins/fourthwall.py "$plugin/fourthwall.py"; \
    touch "$site/yt_dlp_plugins/__init__.py" "$plugin/__init__.py"; \
    /opt/ytdlp/bin/python -c 'import yt_dlp.extractor.kick as k; import yt_dlp.extractor.rumble as r; import yt_dlp.downloader as d; from yt_dlp.extractor import gen_extractor_classes; from yt_dlp.globals import plugin_dirs; from yt_dlp.plugins import load_all_plugins; plugin_dirs.value = ["default"]; load_all_plugins(); classes = list(gen_extractor_classes()); assert hasattr(k.KickBaseIE, "_live_video_id"); assert "(?P<tab>" in r.RumbleChannelIE._VALID_URL; assert "kick_live_chat" in d.PROTOCOL_MAP; assert "twitch_live_chat" in d.PROTOCOL_MAP; assert all(next(ie.ie_key() for ie in classes if ie.suitable("https://benavery.live/supporters/" + path)) == "Fourthwall" for path in ("videos/173443", "video_embeds/episode", "live_streams/203217")); assert next(ie.ie_key() for ie in classes if ie.suitable("https://benavery.live/supporters/videos")) == "FourthwallPlaylist"'; \
    ln -s /opt/ytdlp/bin/yt-dlp /usr/local/bin/yt-dlp

# Startup must not run `yt-dlp -U`; that would replace this tree.
ENV YTDLP_PINNED=1

COPY docker/ytdlp/archive_tail.py /opt/ytdlp/archive_tail.py

COPY --link --from=builder /app/rewind ./
COPY --link --from=builder /app/show-note-workspace ./

USER appuser

EXPOSE 8080

ENTRYPOINT ["./rewind"]
CMD ["serve"]
