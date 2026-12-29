# syntax=docker/dockerfile:1.7
#
# Thin rewind-ml image. GGML / Ollama / ONNX weights and GPU runners are NOT
# baked in. First container start downloads Ollama + a vision venv into
# /runtime (compose maps ./bin/runtime). Whisper.cpp is still compiled here
# because there is no official CUDA whisper-cli tarball.
#
#   docker build -f ml.Dockerfile --target runtime-cpu  -t rewind-ml:cpu  .
#   docker build -f ml.Dockerfile --target runtime-cuda -t rewind-ml:cuda .
#   docker build -f ml.Dockerfile --target runtime-rocm -t rewind-ml:rocm .

ARG WHISPER_CPP_REF=v1.7.6
ARG GO_VERSION=1.26

# ==============================================================================
# Go worker
# ==============================================================================
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS go-builder
ARG TARGETARCH
WORKDIR /app
COPY go.mod go.sum* ./
RUN --mount=type=cache,id=rewind-go-mod,target=/go/pkg/mod,sharing=locked go mod download
# Packages ./cmd/ml imports. Web-only trees such as internal/stitch stay out
# so a UI edit does not recompile this worker. Word-gap alignment is
# internal/wordalign plus the WhisperX client in internal/alignment.
COPY cmd/ml ./cmd/ml
COPY internal/alignment ./internal/alignment
COPY internal/analysistimeline ./internal/analysistimeline
COPY internal/analyze ./internal/analyze
COPY internal/analyzer ./internal/analyzer
COPY internal/application ./internal/application
COPY internal/audioevents ./internal/audioevents
COPY internal/automarkers ./internal/automarkers
COPY internal/channelid ./internal/channelid
COPY internal/channellinks ./internal/channellinks
COPY internal/clipjudge ./internal/clipjudge
COPY internal/clipready ./internal/clipready
COPY internal/comments ./internal/comments
COPY internal/config ./internal/config
COPY internal/contextwindow ./internal/contextwindow
COPY internal/db ./internal/db
COPY internal/deadzone ./internal/deadzone
COPY internal/diarize ./internal/diarize
COPY internal/events ./internal/events
COPY internal/frames ./internal/frames
COPY internal/imagegen ./internal/imagegen
COPY internal/ingest ./internal/ingest
COPY internal/livedvr ./internal/livedvr
COPY internal/interfaceprefs ./internal/interfaceprefs
COPY internal/jsnum ./internal/jsnum
COPY internal/library ./internal/library
COPY internal/masterguard ./internal/masterguard
COPY internal/mediaformat ./internal/mediaformat
COPY internal/modelruntime ./internal/modelruntime
COPY internal/modeldownloads ./internal/modeldownloads
COPY internal/observability ./internal/observability
COPY internal/osint ./internal/osint
COPY internal/poster ./internal/poster
COPY internal/runner ./internal/runner
COPY internal/runtimecfg ./internal/runtimecfg
COPY internal/scratch ./internal/scratch
COPY internal/speakeridentity ./internal/speakeridentity
COPY internal/storage ./internal/storage
COPY internal/textcls ./internal/textcls
COPY internal/thumbtmpl ./internal/thumbtmpl
COPY internal/topics ./internal/topics
COPY internal/transcription ./internal/transcription
COPY internal/videoid ./internal/videoid
COPY internal/vision ./internal/vision
COPY internal/voicecampaign ./internal/voicecampaign
COPY internal/voicematch ./internal/voicematch
COPY internal/waveform ./internal/waveform
COPY internal/webhooks ./internal/webhooks
COPY internal/wiki ./internal/wiki
COPY internal/wordalign ./internal/wordalign
COPY pkg/archive ./pkg/archive
COPY pkg/captions ./pkg/captions
COPY pkg/censor ./pkg/censor
COPY pkg/encryption ./pkg/encryption
COPY pkg/ffmpeg ./pkg/ffmpeg
COPY pkg/plugin ./pkg/plugin
COPY pkg/typefaces ./pkg/typefaces
COPY pkg/useragent ./pkg/useragent
COPY pkg/utils/commentfmt ./pkg/utils/commentfmt
COPY pkg/utils/crops ./pkg/utils/crops
COPY pkg/utils/crypto ./pkg/utils/crypto
COPY pkg/utils/format ./pkg/utils/format
COPY pkg/utils/language ./pkg/utils/language
COPY pkg/utils/passwords ./pkg/utils/passwords
COPY pkg/videoinfo ./pkg/videoinfo
COPY pkg/ytdlp ./pkg/ytdlp
RUN --mount=type=cache,id=rewind-go-mod,target=/go/pkg/mod,sharing=locked --mount=type=cache,id=rewind-go-build,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -o ml ./cmd/ml

# ==============================================================================
# Pinned, checksum-verified llama.cpp server builds. Keep llama and whisper
# libraries isolated. The ROCm target uses native CPU inference for GGUF.
# ==============================================================================
FROM --platform=$BUILDPLATFORM ubuntu:22.04 AS llama-fetch
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/*
RUN <<'EOF'
set -eu
cat >/usr/local/bin/fetch-llama <<'SCRIPT'
#!/bin/sh
set -eu
case "$1" in
  amd64)  suffix=x64; sha=59087e9af2e630a53bc41949c297b69a34d8c2b5aa6b60e1aa1fe11804d0a76b ;;
  arm64)  suffix=arm64; sha=529eec8ca95e3efda5bfe0adc5d9b14ea034dfeb43d6916028f75e74aa071b8d ;;
  cuda)   suffix=cuda-12.8-x64; sha=894a5a682bf6dd95782b2f3225da8eb042ec99dc1d934b0d6d8ac1088a2b9ef9 ;;
  *) echo "Unsupported llama.cpp architecture $1" >&2; exit 1 ;;
esac
curl -fSL --retry 4 "https://github.com/ggml-org/llama.cpp/releases/download/b12977/llama-b12977-bin-ubuntu-${suffix}.tar.gz" -o /tmp/llama.tgz
echo "$sha  /tmp/llama.tgz" | sha256sum -c -
mkdir /opt/llama
tar -xzf /tmp/llama.tgz --strip-components=1 -C /opt/llama
test -x /opt/llama/llama-server
rm /tmp/llama.tgz
SCRIPT
chmod +x /usr/local/bin/fetch-llama
EOF
FROM llama-fetch AS llama-cpu
ARG TARGETARCH
RUN fetch-llama "$TARGETARCH"

FROM llama-fetch AS llama-cuda
ARG TARGETARCH
RUN test "$TARGETARCH" = amd64 && fetch-llama cuda

# The upstream CUDA and ARM64 binaries need glibc 2.38+ and GLIBCXX_3.4.32. Keep
# Ubuntu 22.04 for existing Python venvs; only the server gets a private
# interpreter and C/C++ libraries. No global linker configuration changes.
FROM ubuntu:24.04 AS llama-runtime-tools
RUN apt-get update && apt-get install -y --no-install-recommends patchelf libstdc++6 && rm -rf /var/lib/apt/lists/*
RUN <<'EOF'
set -eu
cat >/usr/local/bin/prepare-llama <<'SCRIPT'
#!/bin/sh
set -eu
case "$(dpkg --print-architecture)" in
  amd64) triplet=x86_64-linux-gnu; loader=ld-linux-x86-64.so.2 ;;
  arm64) triplet=aarch64-linux-gnu; loader=ld-linux-aarch64.so.1 ;;
  *) exit 1 ;;
esac
cd /opt/llama
mkdir lib-runtime
for lib in "$loader" libc.so.6 libm.so.6 libstdc++.so.6 libgcc_s.so.1 libpthread.so.0 libdl.so.2 librt.so.1 libresolv.so.2; do
    cp -L "/usr/lib/$triplet/$lib" "lib-runtime/$lib"
done
patchelf --add-needed /opt/llama/lib-runtime/libm.so.6 llama-server
patchelf --set-interpreter "/opt/llama/lib-runtime/$loader" \
    --force-rpath --set-rpath '/opt/llama/lib-runtime:/opt/llama' llama-server
SCRIPT
chmod +x /usr/local/bin/prepare-llama
EOF

FROM llama-runtime-tools AS llama-cuda-runtime
COPY --from=llama-cuda /opt/llama/llama-server /opt/llama/llama-server
RUN prepare-llama

FROM llama-runtime-tools AS llama-cpu-arm64
COPY --from=llama-cpu /opt/llama /opt/llama
RUN prepare-llama

FROM llama-cpu AS llama-cpu-amd64
FROM llama-cpu-${TARGETARCH} AS llama-cpu-runtime

# ==============================================================================
# whisper.cpp builders (compile only; binary is copied into slim runtimes)
# ==============================================================================
FROM ubuntu:22.04 AS whisper-cpu-builder
ARG WHISPER_CPP_REF
RUN apt-get update && apt-get install -y --no-install-recommends git cmake make g++ ca-certificates && rm -rf /var/lib/apt/lists/*
RUN git clone --depth 1 --branch ${WHISPER_CPP_REF} https://github.com/ggml-org/whisper.cpp.git /src
WORKDIR /src
RUN cmake -B build -DGGML_NATIVE=OFF -DBUILD_SHARED_LIBS=OFF -DWHISPER_BUILD_EXAMPLES=ON && \
    cmake --build build -j"$(getconf _NPROCESSORS_ONLN)" --target whisper-cli --target whisper-server && \
    cp build/bin/whisper-cli /whisper-cli && \
    cp build/bin/whisper-server /whisper-server

FROM nvidia/cuda:12.4.1-devel-ubuntu22.04 AS whisper-cuda-builder
ARG WHISPER_CPP_REF
RUN apt-get update && apt-get install -y --no-install-recommends git cmake make g++ ca-certificates && \
    rm -rf /var/lib/apt/lists/*
RUN ln -sf /usr/local/cuda/lib64/stubs/libcuda.so /usr/local/cuda/lib64/stubs/libcuda.so.1
ENV LIBRARY_PATH=/usr/local/cuda/lib64/stubs
ENV LD_LIBRARY_PATH=/usr/local/cuda/lib64/stubs
RUN git clone --depth 1 --branch ${WHISPER_CPP_REF} https://github.com/ggml-org/whisper.cpp.git /src
WORKDIR /src
RUN cmake -B build -DGGML_CUDA=ON -DWHISPER_BUILD_EXAMPLES=ON && \
    cmake --build build -j"$(nproc)" --target whisper-cli --target whisper-server && \
    cp build/bin/whisper-cli /whisper-cli && \
    cp build/bin/whisper-server /whisper-server
RUN mkdir -p /whisper-libs && \
    find /src/build -type f \( -name 'libwhisper.so*' -o -name 'libggml*.so*' \) -exec cp -a {} /whisper-libs/ \;

FROM rocm/dev-ubuntu-22.04:6.1 AS whisper-rocm-builder
ARG WHISPER_CPP_REF
RUN apt-get update && apt-get install -y --no-install-recommends git cmake make g++ ca-certificates && \
    rm -rf /var/lib/apt/lists/*
RUN git clone --depth 1 --branch ${WHISPER_CPP_REF} https://github.com/ggml-org/whisper.cpp.git /src
WORKDIR /src
RUN cmake -B build -DGGML_HIP=ON -DAMDGPU_TARGETS="gfx906;gfx90a;gfx1030;gfx1100" -DWHISPER_BUILD_EXAMPLES=ON && \
    cmake --build build -j"$(nproc)" --target whisper-cli --target whisper-server && \
    cp build/bin/whisper-cli /whisper-cli && \
    cp build/bin/whisper-server /whisper-server

# ==============================================================================
# TARGET: CPU
# ==============================================================================
FROM ubuntu:22.04 AS runtime-cpu
COPY --from=llama-cpu-runtime /opt/llama /opt/llama
LABEL org.opencontainers.image.source="https://github.com/ThirdCoastInteractive/Rewind"
LABEL org.opencontainers.image.description="Rewind ML worker (whisper.cpp CPU; Ollama/vision downloaded at start)"
LABEL org.opencontainers.image.licenses="MIT"
RUN apt-get update && apt-get install -y --no-install-recommends \
        ffmpeg ca-certificates curl libgomp1 libglib2.0-0 libgl1 \
        python3 python3-venv python3-pip python3-dev g++ \
    && rm -rf /var/lib/apt/lists/*
RUN groupadd -g 1000 appuser && useradd -u 1000 -g appuser -m -s /bin/bash appuser
WORKDIR /app
RUN mkdir -p /downloads /models/whisper /models/gguf /models/ollama /models/vision /models/diarize /models/audio_events /models/alignment /models/imagegen /runtime /runtime/imagegen /runtime/diarize /runtime/alignment /runtime/alignment-scratch && \
    chown -R appuser:appuser /downloads /models /runtime
COPY --from=whisper-cpu-builder /whisper-cli /usr/local/bin/whisper-cli
COPY --from=whisper-cpu-builder /whisper-server /usr/local/bin/whisper-server
COPY services/vision/ /opt/vision/
COPY services/textcls/ /opt/textcls/
COPY services/diarize/ /opt/diarize/
COPY services/audio_events/ /opt/audio_events/
COPY services/alignment/ /opt/alignment/
COPY services/imagegen/ /opt/imagegen/
COPY --link --from=go-builder /app/ml ./
RUN mkdir -p /runtime/audio_events && chown appuser:appuser /runtime/audio_events
# Copied ONNX weights were root mode 600, so appuser hit EACCES (N-73).
RUN chmod -R a+rX /opt/vision /models/vision
USER appuser
ENV WHISPER_CMD=whisper-cli
ENV WHISPER_SERVER=whisper-server
ENV WHISPER_MODEL_DIR=/models/whisper
ENV OLLAMA_MODELS=/models/ollama
ENV GGUF_MODEL_DIR=/models/gguf
ENV REWIND_LLAMA_SERVER=/opt/llama/llama-server
RUN /opt/llama/llama-server --version
ENV OLLAMA_HOST=127.0.0.1:11434
ENV OLLAMA_KEEP_ALIVE=0
ENV RUNTIME_DIR=/runtime
ENV CONTEXT_MODEL=qwen3.8:27b
ENV VISION_URL=http://127.0.0.1:3003
ENV VISION_MODEL_DIR=/models/vision
ENV VISION_APP_DIR=/opt/vision
ENV TEXTCLS_APP_DIR=/opt/textcls
ENV DIARIZE_APP_DIR=/opt/diarize
ENV DIARIZE_URL=http://127.0.0.1:3005
ENV DIARIZE_MODEL_DIR=/models/diarize
ENV AUDIO_EVENTS_APP_DIR=/opt/audio_events
ENV AUDIO_EVENTS_URL=http://127.0.0.1:3006
ENV AUDIO_EVENTS_MODEL_DIR=/models/audio_events
ENV ALIGNMENT_APP_DIR=/opt/alignment
ENV ALIGNMENT_LOCK=/opt/alignment/requirements.txt
ENV ALIGNMENT_MODEL_DIR=/models/alignment
ENV ALIGNMENT_SCRATCH_DIR=/runtime/alignment-scratch
ENV ALIGNMENT_CPU_THREADS=2
ENV ALIGNMENT_URL=http://127.0.0.1:3007
ENV IMAGEGEN_URL=http://127.0.0.1:3008
ENV IMAGEGEN_APP_DIR=/opt/imagegen
ENV IMAGEGEN_STAMP=/models/imagegen/installed.json
VOLUME ["/models/whisper", "/models/gguf", "/models/ollama", "/models/vision", "/models/diarize", "/models/audio_events", "/models/alignment", "/runtime", "/downloads"]
CMD ["./ml"]

# ==============================================================================
# TARGET: NVIDIA CUDA
# ==============================================================================
# ONNX Runtime's CUDA wheel requires cuDNN 9; the plain CUDA runtime image
# provides CUDA libraries but does not include libcudnn.so.9.
FROM nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04 AS runtime-cuda
COPY --from=llama-cuda /opt/llama /opt/llama
LABEL org.opencontainers.image.source="https://github.com/ThirdCoastInteractive/Rewind"
LABEL org.opencontainers.image.description="Rewind ML worker (whisper.cpp CUDA; Ollama/vision downloaded at start)"
LABEL org.opencontainers.image.licenses="MIT"
RUN apt-get update && apt-get install -y --no-install-recommends \
        ffmpeg ca-certificates curl libopenblas0 libgomp1 libglib2.0-0 libgl1 \
        python3 python3-venv python3-pip python3-dev gcc g++ \
    && rm -rf /var/lib/apt/lists/*
RUN groupadd -g 1000 appuser && useradd -u 1000 -g appuser -m -s /bin/bash appuser
WORKDIR /app
RUN mkdir -p /downloads /models/whisper /models/gguf /models/ollama /models/vision /models/diarize /models/audio_events /models/alignment /models/imagegen /runtime /runtime/imagegen /runtime/diarize /runtime/alignment /runtime/alignment-scratch && \
    chown -R appuser:appuser /downloads /models /runtime
COPY --from=whisper-cuda-builder /whisper-cli /usr/local/bin/whisper-cli
COPY --from=whisper-cuda-builder /whisper-server /usr/local/bin/whisper-server
COPY --from=whisper-cuda-builder /whisper-libs/ /usr/local/lib/
RUN ldconfig
COPY --from=llama-cuda-runtime /opt/llama/ /opt/llama/
COPY services/vision/ /opt/vision/
COPY services/textcls/ /opt/textcls/
COPY services/diarize/ /opt/diarize/
COPY services/audio_events/ /opt/audio_events/
COPY services/alignment/ /opt/alignment/
COPY services/imagegen/ /opt/imagegen/
COPY --link --from=go-builder /app/ml ./
RUN mkdir -p /runtime/audio_events && chown appuser:appuser /runtime/audio_events
# Copied ONNX weights were root mode 600, so appuser hit EACCES (N-73).
RUN chmod -R a+rX /opt/vision /models/vision
USER appuser
ENV WHISPER_CMD=whisper-cli
ENV WHISPER_SERVER=whisper-server
ENV WHISPER_MODEL_DIR=/models/whisper
ENV OLLAMA_MODELS=/models/ollama
ENV GGUF_MODEL_DIR=/models/gguf
ENV REWIND_LLAMA_SERVER=/opt/llama/llama-server
RUN /opt/llama/llama-server --version
ENV OLLAMA_HOST=127.0.0.1:11434
ENV OLLAMA_KEEP_ALIVE=0
ENV RUNTIME_DIR=/runtime
ENV CONTEXT_MODEL=qwen3.8:27b
ENV VISION_URL=http://127.0.0.1:3003
ENV VISION_MODEL_DIR=/models/vision
ENV VISION_APP_DIR=/opt/vision
ENV TEXTCLS_APP_DIR=/opt/textcls
ENV DIARIZE_APP_DIR=/opt/diarize
ENV DIARIZE_URL=http://127.0.0.1:3005
ENV DIARIZE_MODEL_DIR=/models/diarize
ENV AUDIO_EVENTS_APP_DIR=/opt/audio_events
ENV AUDIO_EVENTS_URL=http://127.0.0.1:3006
ENV AUDIO_EVENTS_MODEL_DIR=/models/audio_events
ENV ALIGNMENT_APP_DIR=/opt/alignment
ENV ALIGNMENT_LOCK=/opt/alignment/requirements.txt
ENV ALIGNMENT_MODEL_DIR=/models/alignment
ENV ALIGNMENT_SCRATCH_DIR=/runtime/alignment-scratch
ENV ALIGNMENT_CPU_THREADS=2
ENV ALIGNMENT_URL=http://127.0.0.1:3007
ENV IMAGEGEN_URL=http://127.0.0.1:3008
ENV IMAGEGEN_APP_DIR=/opt/imagegen
ENV IMAGEGEN_STAMP=/models/imagegen/installed.json
ENV NVIDIA_VISIBLE_DEVICES=all
ENV NVIDIA_DRIVER_CAPABILITIES=compute,utility
VOLUME ["/models/whisper", "/models/gguf", "/models/ollama", "/models/vision", "/models/diarize", "/models/audio_events", "/models/alignment", "/runtime", "/downloads"]
CMD ["./ml"]

# ==============================================================================
# TARGET: AMD ROCm
# ==============================================================================
FROM rocm/dev-ubuntu-22.04:6.1 AS runtime-rocm
COPY --from=llama-cpu /opt/llama /opt/llama
LABEL org.opencontainers.image.source="https://github.com/ThirdCoastInteractive/Rewind"
LABEL org.opencontainers.image.description="Rewind ML worker (whisper.cpp ROCm; Ollama/vision downloaded at start)"
LABEL org.opencontainers.image.licenses="MIT"
RUN apt-get update && apt-get install -y --no-install-recommends \
        ffmpeg ca-certificates curl libgomp1 libglib2.0-0 libgl1 \
        python3 python3-venv python3-pip python3-dev g++ \
    && rm -rf /var/lib/apt/lists/*
RUN groupadd -g 1000 appuser && useradd -u 1000 -g appuser -m -s /bin/bash appuser
WORKDIR /app
RUN mkdir -p /downloads /models/whisper /models/gguf /models/ollama /models/vision /models/diarize /models/audio_events /models/alignment /models/imagegen /runtime /runtime/imagegen /runtime/diarize /runtime/alignment /runtime/alignment-scratch && \
    chown -R appuser:appuser /downloads /models /runtime
COPY --from=whisper-rocm-builder /whisper-cli /usr/local/bin/whisper-cli
COPY --from=whisper-rocm-builder /whisper-server /usr/local/bin/whisper-server
COPY services/vision/ /opt/vision/
COPY services/textcls/ /opt/textcls/
COPY services/diarize/ /opt/diarize/
COPY services/audio_events/ /opt/audio_events/
COPY services/alignment/ /opt/alignment/
COPY services/imagegen/ /opt/imagegen/
COPY --link --from=go-builder /app/ml ./
RUN mkdir -p /runtime/audio_events && chown appuser:appuser /runtime/audio_events
# Copied ONNX weights were root mode 600, so appuser hit EACCES (N-73).
RUN chmod -R a+rX /opt/vision /models/vision
USER appuser
ENV WHISPER_CMD=whisper-cli
ENV WHISPER_SERVER=whisper-server
ENV WHISPER_MODEL_DIR=/models/whisper
ENV OLLAMA_MODELS=/models/ollama
ENV GGUF_MODEL_DIR=/models/gguf
ENV REWIND_LLAMA_SERVER=/opt/llama/llama-server
RUN /opt/llama/llama-server --version
ENV OLLAMA_HOST=127.0.0.1:11434
ENV OLLAMA_KEEP_ALIVE=0
ENV RUNTIME_DIR=/runtime
ENV ML_RUNTIME=runtime-rocm
ENV CONTEXT_MODEL=qwen3.8:27b
ENV VISION_URL=http://127.0.0.1:3003
ENV VISION_MODEL_DIR=/models/vision
ENV VISION_APP_DIR=/opt/vision
ENV TEXTCLS_APP_DIR=/opt/textcls
ENV DIARIZE_APP_DIR=/opt/diarize
ENV DIARIZE_URL=http://127.0.0.1:3005
ENV DIARIZE_MODEL_DIR=/models/diarize
ENV AUDIO_EVENTS_APP_DIR=/opt/audio_events
ENV AUDIO_EVENTS_URL=http://127.0.0.1:3006
ENV AUDIO_EVENTS_MODEL_DIR=/models/audio_events
ENV ALIGNMENT_APP_DIR=/opt/alignment
ENV ALIGNMENT_LOCK=/opt/alignment/requirements.txt
ENV ALIGNMENT_MODEL_DIR=/models/alignment
ENV ALIGNMENT_SCRATCH_DIR=/runtime/alignment-scratch
ENV ALIGNMENT_CPU_THREADS=2
ENV ALIGNMENT_URL=http://127.0.0.1:3007
ENV IMAGEGEN_URL=http://127.0.0.1:3008
ENV IMAGEGEN_APP_DIR=/opt/imagegen
ENV IMAGEGEN_STAMP=/models/imagegen/installed.json
VOLUME ["/models/whisper", "/models/gguf", "/models/ollama", "/models/vision", "/models/diarize", "/models/audio_events", "/models/alignment", "/runtime", "/downloads"]
CMD ["./ml"]

FROM runtime-cpu
