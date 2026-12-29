# Exercise the launcher against real local images in a private, disposable
# Compose project. No registry operations. Use -PreviousImage for an upgrade.
param(
    [string]$WebImage='rewind-isolated-install:web-amd64',
    [string]$MLImage='rewind-isolated-install:ml-multi',
    [string]$DBImage='rewind-isolated-install:pg-multi',
    [string]$PreviousImage,
    [string]$CUDAImage,
    [ValidateSet('amd64','arm64')][string]$Architecture='amd64'
)
$ErrorActionPreference='Stop'
$project='rewind-zip-'+[guid]::NewGuid().ToString('N')
$root=Split-Path -Parent $PSScriptRoot
$temp=Join-Path ([IO.Path]::GetTempPath()) $project
$rewindFolder=Join-Path $temp 'Extracted Rewind'
$zipPath=Join-Path $temp 'Rewind.zip'
$environmentFile=Join-Path $rewindFolder '.env'
$gpuMarker=Join-Path $rewindFolder 'bin/enable-cuda'
$null=[IO.Directory]::CreateDirectory($temp)
Add-Type -AssemblyName System.IO.Compression.FileSystem
$images=@($WebImage,$MLImage,$DBImage)
if ($PreviousImage) { $images += $PreviousImage }
if ($CUDAImage) { $images += $CUDAImage }
foreach ($image in $images) {
    if ($image -notmatch '^[a-zA-Z0-9_./:-]+$') { throw 'Use a local image tag.' }
    docker image inspect $image --format '{{.ID}}' | Out-Null
    if ($LASTEXITCODE) { throw "Build or load the local test image $image before this test." }
}
$zip=[IO.Compression.ZipFile]::Open($zipPath,'Create')
try {
    foreach ($name in '.env.example','docker-compose.yml','hwaccel.ml.yml','Start Rewind.cmd',
        'scripts/start-rewind.ps1','scripts/start-rewind.sh','scripts/rewind-maintenance.ps1') {
        $null=[IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip,(Join-Path $root $name),$name)
    }
} finally { $zip.Dispose() }
[IO.Compression.ZipFile]::ExtractToDirectory($zipPath,$rewindFolder)
$env:COMPOSE_PROJECT_NAME=$project
$env:DOCKER_DEFAULT_PLATFORM="linux/$Architecture"
$env:COMPOSE_FILE='docker-compose.yml;fixture.yml'
foreach ($key in @('DATABASE_DSN','POSTGRES_USER','POSTGRES_PASSWORD','POSTGRES_DB','SESSION_SECRET','ENCRYPTION_KEY','BASE_URL')) {
    Remove-Item -LiteralPath "Env:\$key" -ErrorAction SilentlyContinue
}
$env:FIXTURE_IMAGE=if ($PreviousImage) { $PreviousImage } else { $WebImage }
$env:FIXTURE_ML_IMAGE=$MLImage
$env:ML_IMAGE_SUFFIX=$null
$env:WEBSERVER_PORT=$null
$env:REWIND_ARCHIVE_HOST_PATH=$null
$env:REWIND_BIND_ADDRESS=$null
# Keep the real service commands, dependencies, health checks and local mounts.
# Isolate all external calls, avoid fixed UDP ports and use an anonymous DB disk.
[IO.File]::WriteAllText((Join-Path $rewindFolder 'fixture.yml'),@"
services:
  postgres:
    image: $DBImage
    pull_policy: never
    platform: linux/$Architecture
    volumes: !override
      - fixture-db:/var/lib/postgresql/data
  rewind:
    image: `${FIXTURE_IMAGE}
    pull_policy: never
    platform: linux/$Architecture
    networks: [rewind-network, fixture-browser]
    environment:
      YTDLP_PINNED: "1"
    ports: !override
      - "127.0.0.1:`${WEBSERVER_PORT}:8080"
  rewind-ml:
    image: `${FIXTURE_ML_IMAGE}
    pull_policy: never
    platform: linux/$Architecture
  vision-model-storage:
    image: $MLImage
    pull_policy: never
    platform: linux/$Architecture
volumes:
  fixture-db:
networks:
  rewind-network:
    internal: true
  fixture-browser:
    driver: bridge
    driver_opts:
      com.docker.network.bridge.enable_ip_masquerade: "false"
"@)
Push-Location -LiteralPath $rewindFolder
try {
    . (Join-Path $rewindFolder 'scripts/rewind-maintenance.ps1')
    function Start-Fixture([string]$Mode='start') {
        $result=& .\scripts\start-rewind.ps1 -Action $Mode -NoBrowser -StorageTargetGB 5 6>&1 | Out-String
        if ($LASTEXITCODE -or $result -notmatch 'Open Rewind at http://localhost:(\d+)') {
            docker compose ps --all
            throw 'Launcher did not reach the browser step.'
        }
        $url="http://localhost:$($Matches[1])"
        if ((Invoke-WebRequest -Uri "$url/healthz" -UseBasicParsing -TimeoutSec 10).StatusCode -ne 200) { throw 'Health failed.' }
        if ($env:FIXTURE_IMAGE -eq $WebImage -and $result -notmatch 'Setup code: ') { throw 'Setup code absent on an unregistered installation.' }
    }
    function Invoke-FixtureQuery([string]$Sql) {
        Invoke-RewindDocker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U rewind -d rewind -Atc $Sql
    }
    Start-Fixture
    $first=[IO.File]::ReadAllText($environmentFile)
    if ($first -notmatch 'REWIND_BIND_ADDRESS=127.0.0.1' -or $first -notmatch 'REWIND_STORAGE_TARGET_GB=5') { throw 'Invalid first-run settings.' }
    Invoke-FixtureQuery 'CREATE TABLE fixture_preserved(id int PRIMARY KEY); INSERT INTO fixture_preserved VALUES (41);' | Out-Null
    if ($PreviousImage) {
        $env:FIXTURE_IMAGE=$WebImage
        Start-Fixture update
    }
    Start-Fixture
    if ([IO.File]::ReadAllText($environmentFile) -cne $first) { throw 'Restart changed settings.' }
    if ($CUDAImage) {
        $env:FIXTURE_ML_IMAGE=$CUDAImage
        Start-Fixture gpu
        Start-Fixture
        if (-not (Test-Path -LiteralPath $gpuMarker)) { throw 'GPU preference was not retained.' }
        if ((Invoke-RewindDocker compose exec -T rewind-ml printenv ML_RUNTIME) -ne 'runtime-cuda') { throw 'CUDA runtime was not selected.' }
        Invoke-RewindDocker compose exec -T rewind-ml nvidia-smi --query-gpu=name '--format=csv,noheader'
        $env:FIXTURE_ML_IMAGE=$MLImage
        Start-Fixture cpu
        if ((Invoke-RewindDocker compose exec -T rewind-ml printenv ML_RUNTIME) -ne 'runtime-cpu') { throw 'CPU runtime was not restored.' }
        if ((Test-Path -LiteralPath $gpuMarker) -or [IO.File]::ReadAllText($environmentFile) -cne $first) { throw 'CPU fallback changed installation settings.' }
        Write-Host 'Optional NVIDIA startup, restart and CPU fallback passed.'
    }
    if ((Invoke-FixtureQuery "SELECT to_regclass('editorial_jobs') IS NOT NULL AND to_regclass('creative_revisions') IS NOT NULL AND EXISTS (SELECT FROM fixture_preserved WHERE id=41)") -ne 't') { throw 'Expected the saved row and the Clipping and Creative tables after startup.' }
    Write-Host "ZIP installation, restart and migration checks passed on linux/$Architecture."
} finally {
    try {
        if ((Test-Path -LiteralPath $environmentFile) -and $env:COMPOSE_PROJECT_NAME -eq $project) {
            docker compose -p $project down --volumes --timeout 8
            if ($LASTEXITCODE) { throw "Check isolated project $project before discarding its fixture." }
        }
    } finally { Pop-Location }
    $resolved=(Resolve-Path -LiteralPath $temp).Path
    if ((Split-Path -Parent $resolved) -eq ([IO.Path]::GetTempPath()).TrimEnd('\','/') -and (Split-Path -Leaf $resolved) -eq $project) {
        Remove-Item -LiteralPath $resolved -Recurse -Force
    }
}
