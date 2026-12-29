# Verify an installation without touching the archive

These checks use disposable projects, generated credentials and local Docker images. Run them from a source checkout with no custom Compose environment. They do not need a publishing account. Never supply your live project name or database.

## Check the launchers and release archive

Run the following from Bash. Run `powershell.exe -NoProfile -ExecutionPolicy Bypass -File scripts/test-start-rewind.ps1` on Windows too. The launcher tests use a fake Docker command to exercise unavailable hardware, occupied ports, successful updates and failed downloads. The integration tests below use real containers.

```bash
bash scripts/test-start-rewind.sh
python3 scripts/test-install-artifacts.py
python3 scripts/test-ml-compose.py
bash scripts/check-release.sh
```

The Compose test checks the default and pinned image tags, device settings and GPU access for CPU and CUDA. It needs Docker Compose and runs without a GPU.

For a committed public tree, also run `python3 scripts/test-install-artifacts.py --commit HEAD`. This checks the generated ZIP, including Windows and Linux launch files, skills, linked references and accidental inclusion of private state.

## Test fresh installs and upgrades

Use a builder with Linux x64 and ARM64 support and a multi-platform image store. For a single native architecture, replace the platform list with `linux/amd64` or `linux/arm64`. These example commands create local tags for the tests. Use fresh tags if you already have images with these names.

```bash
docker buildx build --platform linux/amd64,linux/arm64 --load -f docker/postgres-vector.Dockerfile -t rewind-isolated-install:pg-multi .
docker buildx build --platform linux/amd64,linux/arm64 --load -f ml.Dockerfile --target runtime-cpu -t rewind-isolated-install:ml-multi .
docker buildx build --platform linux/amd64,linux/arm64 --load -f rewind.Dockerfile -t rewind-isolated-install:web-multi .
bash scripts/test-linux-install.sh amd64
bash scripts/test-linux-install.sh arm64
```

The Linux test needs Bash, zip, unzip, curl and Docker Compose. It extracts the launcher files, checks health, registration and writable storage, then verifies that a saved row and the installation settings survive a restart and an update. Compose overrides isolate the database, network and published ports. Hardware emulation tests container compatibility. Verify Windows startup with the extracted desktop fixture and Linux startup with the shell fixture.

In Windows PowerShell, run the extracted ZIP fixture with the same local tags. To test an upgrade, supply an already downloaded release tag with `-PreviousImage`. To test NVIDIA, provide a locally built CUDA image with `-CUDAImage` on a GPU-capable x64 machine.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File scripts/test-desktop-install.ps1 -WebImage rewind-isolated-install:web-multi
powershell.exe -NoProfile -ExecutionPolicy Bypass -File scripts/test-desktop-install.ps1 -WebImage rewind-isolated-install:web-multi -PreviousImage ghcr.io/thirdcoastinteractive/rewind:0.2.1
```

The upgrade fixture starts the previous release on a disposable database and inserts a test row. It runs **Update** with the local image for the new version and checks that the test row and settings survived and that the Clipping and Creative tables exist.

## Test actual transcription

Use a test model that is already installed. For example, set `WHISPER_MODEL_DIR` to a directory containing `ggml-small.bin`, put `whisper-cli` on the path and run the following inside a compatible development environment. The operation generates its own audio and requires an encoder pass. On a CUDA-capable runtime, repeat with `WHISPER_DEVICE=cuda` to require confirmed GPU inference.

```bash
REWIND_TEST_WHISPER=small WHISPER_DEVICE=cpu go test -count=1 -v ./internal/modelruntime -run '^TestInstalledWhisperInference$'
```
