[CmdletBinding()]
param(
    [switch]$NoBrowser,
    [ValidateSet('start','stop','check','update','diagnose','limit','gpu','cpu')][string]$Action,
    [string]$RecordingFolder,
    [ValidateRange(0,99999999)][int]$StorageTargetGB = 0
)

$ErrorActionPreference = 'Stop'

function Find-RewindWebPort {
    foreach ($port in @(8080, 8088, 8181, 8282, 8383, 8484)) {
        $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, $port)
        try {
            $listener.ExclusiveAddressUse = $true
            $listener.Start()
            return $port
        } catch [System.Net.Sockets.SocketException] {
            # Try the next local port before writing any settings.
        } finally {
            $listener.Stop()
        }
    }
    throw 'The usual web addresses are busy. Close other local web apps and start Rewind again.'
}

function Get-RewindDockerEngine {
    # Windows PowerShell treats redirected Docker diagnostics as errors.
    $ErrorActionPreference = 'Continue'
    $engine = docker info --format '{{.OSType}}' 2>$null
    if ($LASTEXITCODE -eq 0) { return $engine }
}

$rewindFolder = Split-Path -Parent $PSScriptRoot
$originalImageSuffix = $env:ML_IMAGE_SUFFIX
Push-Location -LiteralPath $rewindFolder
try {
    Write-Host '[1/3] Checking Docker Desktop...'
    if (-not (Test-Path -LiteralPath 'docker-compose.yml') -or -not (Test-Path -LiteralPath '.env.example')) {
        throw 'Extract the whole Rewind ZIP, including the settings files, before starting Rewind.'
    }
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
        throw 'Install Docker Desktop from https://www.docker.com/products/docker-desktop/ and open it. Then double-click Start Rewind again.'
    }
    $engine = Get-RewindDockerEngine
    if (-not $engine) {
        Write-Host 'Open Docker Desktop now. Rewind will keep checking for two minutes.'
        $deadline = (Get-Date).AddMinutes(2)
        while (-not $engine -and (Get-Date) -lt $deadline) {
            Start-Sleep -Seconds 3
            $engine = Get-RewindDockerEngine
        }
        if (-not $engine) {
            throw 'Docker Desktop is still unavailable. Finish any setup prompts in Docker Desktop and try Start Rewind again.'
        }
    }
    if ($engine -ne 'linux') {
        throw 'Switch Docker Desktop to Linux containers, then try Start Rewind again.'
    }
    $architecture = docker info --format '{{.Architecture}}'
    if ($architecture -notin @('x86_64', 'amd64')) {
        throw "This Windows setup requires an x64 Linux Docker engine. Docker reported $architecture."
    }
    docker compose version *> $null
    if ($LASTEXITCODE -ne 0) {
        throw 'Update Docker Desktop to a version that includes Docker Compose.'
    }

    $environmentFile = Join-Path $rewindFolder '.env'
    $interactive = -not $NoBrowser -and -not $Action
    if (-not (Test-Path -LiteralPath $environmentFile)) {
        if (Test-Path -LiteralPath 'bin/dev/postgres/data/PG_VERSION') { throw 'Existing database found. Put your original .env back before starting.' }
        if ($Action -and $Action -ne 'start') { throw 'Start Rewind once to choose the recordings folder.' }
        if ($interactive) {
            Write-Host 'Welcome to Rewind! Press Enter to accept each suggestion.'
            $RecordingFolder = Read-Host 'Where would you like to keep recordings? [bin\download in this folder]'
        }
        if (-not $RecordingFolder) { $RecordingFolder = Join-Path $rewindFolder 'bin/download' }
        $RecordingFolder = $RecordingFolder.Trim('"')
        if ($RecordingFolder -notmatch '^[a-zA-Z]:[\\/]' -or $RecordingFolder -match "['`$\r\n]") { throw 'Choose a local drive and a complete folder path without dollar signs or apostrophes.' }
        $folder = [IO.Directory]::CreateDirectory($RecordingFolder)
        $probe = Join-Path $folder.FullName ('.rewind-check-' + [guid]::NewGuid())
        try { [IO.File]::Open($probe, [IO.FileMode]::CreateNew).Dispose() }
        catch { throw 'Cannot write to this folder. Choose a writable location for your recordings.' }
        [IO.File]::Delete($probe)
        $free = [Math]::Floor([IO.DriveInfo]::new($folder.Root.FullName).AvailableFreeSpace / 1GB)
        Write-Host "$free GB free on this drive. Docker and models need additional space."
        if (-not $PSBoundParameters.ContainsKey('StorageTargetGB')) {
            $StorageTargetGB = [Math]::Max(1.0, [Math]::Min(250.0, [Math]::Floor($free/2)))
        }
        if ($interactive) {
            $amount = Read-Host "How many GB may recordings, active downloads and exports use? Files are never deleted to meet the limit [$StorageTargetGB]"
            if ($amount) { $StorageTargetGB = $amount }
        }
        if ($StorageTargetGB -lt 1 -or $StorageTargetGB -gt $free) { throw 'Choose at least 1 GB on a disk with sufficient free space.' }
        $preset = 'Recommended'
        $assistant = 'false'
        if ($interactive) {
            if ((Read-Host 'Would you like help setting up transcription? [yes]') -match '^n') { $preset = 'Lightweight' }
            if ((Read-Host 'Would you like to connect an AI assistant? [no]') -match '^y') { $assistant = 'true' }
        }
        $Action = 'start'
        Write-Host 'Creating settings for this installation...'
        $settings = [System.IO.File]::ReadAllText((Join-Path $rewindFolder '.env.example'))
        $port = Find-RewindWebPort
        if ($port -ne 8080) {
            Write-Host "Port 8080 is busy. Rewind will use http://localhost:$port instead."
        }
        $settings = [regex]::Replace($settings, '(?m)^WEBSERVER_PORT=[^\r\n]*', "WEBSERVER_PORT=$port")
        $keys = @('POSTGRES_PASSWORD', 'SESSION_SECRET', 'ENCRYPTION_KEY', 'VISION_TOKEN', 'DIARIZE_TOKEN', 'AUDIO_EVENTS_TOKEN')
        $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
        try {
            foreach ($key in $keys) {
                $bytes = New-Object byte[] 32
                $rng.GetBytes($bytes)
                $value = [System.BitConverter]::ToString($bytes).Replace('-', '').ToLowerInvariant()
                $pattern = '(?m)^' + [regex]::Escape($key) + '=[^\r\n]*'
                if ($settings -notmatch $pattern) {
                    throw "The installer is missing a setting for $key. Extract a fresh copy of Rewind."
                }
                $settings = [regex]::Replace($settings, $pattern, "$key=$value")
            }
        } finally {
            $rng.Dispose()
        }
        $settings = $settings.TrimEnd() + "`n"
        $settings += "REWIND_ARCHIVE_HOST_PATH='$($folder.FullName.Replace('\','/'))'`nREWIND_ARCHIVE_CREATE_HOST_PATH=false`nREWIND_STORAGE_TARGET_GB=$StorageTargetGB`n"
        $settings += "REWIND_SETUP_PRESET=$preset`nREWIND_SETUP_AGENT=$assistant`nREWIND_MODEL_MMAP=false`n"
        $file = [System.IO.File]::Open($environmentFile, [System.IO.FileMode]::CreateNew)
        try {
            $data = [System.Text.Encoding]::UTF8.GetBytes($settings)
            $file.Write($data, 0, $data.Length)
        } finally {
            $file.Dispose()
        }
        if ($preset -eq 'Recommended') { Write-Host 'After signing in, open Setup to choose a transcription model.' }
        if ($assistant -eq 'true') { Write-Host 'To connect an agent after signing in, open Settings > Connections.' }
    } elseif ($interactive) {
        Write-Host '1 Start   2 Stop   3 Check updates   4 Update   5 Diagnose   6 Media limit   7 Acceleration'
        $choice = Read-Host 'What would you like to do? [1]'
        if (-not $choice) { $choice = '1' }
        if ($choice -notmatch '^[1-7]$') { throw 'Choose an option from 1 to 7.' }
        if ($choice -eq '7') {
            Write-Host 'Finish active work first. NVIDIA uses a larger download. CPU works without a GPU.'
            $answer = Read-Host 'Choose gpu for NVIDIA or cpu for standard processing. Press Enter to cancel'
            if ($answer -notin 'gpu','cpu') { return }
            $Action = $answer
        } else {
            $Action = @('start','stop','check','update','diagnose','limit')[[int]$choice - 1]
        }
    }

    $gpuMarker = Join-Path $rewindFolder 'bin/enable-cuda'
    if ($Action -in 'gpu','cpu' -and ($originalImageSuffix -or [IO.File]::ReadAllText($environmentFile) -match '(?m)^(COMPOSE_FILE|ML_IMAGE_SUFFIX)=[^\r\n]+')) {
        throw 'Use your existing Docker configuration to change acceleration.'
    }
    if ($Action -eq 'cpu') {
        if (Test-Path -LiteralPath $gpuMarker) { [IO.File]::Delete($gpuMarker) }
        $Action = 'start'
    }
    if ($Action -eq 'gpu') {
        Write-Host 'Checking NVIDIA access inside Docker before downloading the CUDA image...'
        $container = docker compose ps -aq rewind-ml
        if (-not $container) { throw 'Start Rewind once before enabling acceleration.' }
        $image = docker inspect --format '{{.Image}}' $container
        if ($LASTEXITCODE) { throw 'Start Rewind once before enabling acceleration.' }
        docker run --rm --pull never --network none --gpus all --entrypoint nvidia-smi $image --query-gpu=name '--format=csv,noheader'
        if ($LASTEXITCODE) { throw 'No NVIDIA GPU is available to Docker. Choose Start to continue on CPU.' }
    }
    $gpu = ($Action -eq 'gpu') -or (Test-Path -LiteralPath $gpuMarker)
    if ($gpu) {
        $env:ML_IMAGE_SUFFIX = '-cuda'
        if ($Action -eq 'gpu') {
            docker compose config --quiet
            if ($LASTEXITCODE) { throw 'Extract the complete archive, including hwaccel.ml.yml.' }
            Write-Host 'Starting NVIDIA processing. Test the model in Settings before using it.'
            $Action = 'start'
        }
    }
    if ($Action -eq 'limit') {
        $settings = [IO.File]::ReadAllText($environmentFile)
        if ($interactive) {
            $current = [regex]::Match($settings, '(?m)^REWIND_STORAGE_TARGET_GB=(\d+)').Groups[1].Value
            if (-not $current) { $current = '0' }
            Write-Host "Current media limit is $current GB. Zero means no limit. Finish active work before restarting."
            $amount = Read-Host 'New limit in GB (0 removes the limit, Enter cancels)'
            if (-not $amount) { return }
            if ($amount -notmatch '^(0|[1-7][0-9]{0,7})$') { throw 'Enter a whole number of GB.' }
            $StorageTargetGB = $amount
        } elseif (-not $PSBoundParameters.ContainsKey('StorageTargetGB')) { throw 'Specify a new limit with -StorageTargetGB.' }
        $pattern = '(?m)^REWIND_STORAGE_TARGET_GB=[^\r\n]*'
        if ($settings -match $pattern) {
            $settings = [regex]::Replace($settings,$pattern,"REWIND_STORAGE_TARGET_GB=$StorageTargetGB")
        } else {
            $settings += "`nREWIND_STORAGE_TARGET_GB=$StorageTargetGB`n"
        }
        $tempSettings = "$environmentFile.rewind-$([guid]::NewGuid())"
        try {
            [IO.File]::WriteAllText($tempSettings,$settings,[Text.UTF8Encoding]::new($false))
            docker compose --env-file $tempSettings config --quiet
            if ($LASTEXITCODE) { throw 'Could not validate the change. Settings were preserved.' }
            [IO.File]::Replace($tempSettings,$environmentFile,"$tempSettings.previous")
            [IO.File]::Delete("$tempSettings.previous")
        } finally { [IO.File]::Delete($tempSettings) }
        Write-Host 'Rewind will apply the change on startup. Existing recordings are kept.'
        $Action = 'start'
    }
    if ($Action -and $Action -ne 'start') {
        . (Join-Path $PSScriptRoot 'rewind-maintenance.ps1')
        Invoke-RewindMaintenance $Action
        if ($Action -ne 'update') { return }
    }

    Write-Host '[2/3] Starting Rewind. The first download can take several minutes. Keep this window open.'
    docker compose up -d
    if ($LASTEXITCODE -and $gpu) {
        Write-Host 'NVIDIA startup failed. Returning to standard processing.'
        $env:ML_IMAGE_SUFFIX = $originalImageSuffix
        docker compose up -d
        if (-not $LASTEXITCODE) { [IO.File]::Delete($gpuMarker) }
    } elseif (-not $LASTEXITCODE -and $gpu) {
        $null = [IO.Directory]::CreateDirectory((Split-Path -Parent $gpuMarker))
        [IO.File]::WriteAllText($gpuMarker,'cuda')
    }
    if ($LASTEXITCODE -ne 0) {
        throw 'Rewind could not start. Read the Docker message above. If the web port is in use, see the Getting Started guide.'
    }
    $binding = docker compose port rewind 8080
    if ($LASTEXITCODE -ne 0 -or ($binding -join "`n") -notmatch ':(\d+)(?:\s|$)') {
        throw 'Docker started Rewind without reporting its web port. Check the rewind service in Docker Desktop.'
    }
    $address = "http://localhost:$($Matches[1])"
    Write-Host '[3/3] Waiting for your archive to open...'
    $deadline = (Get-Date).AddMinutes(5)
    $ready = $false
    do {
        try {
            $health = Invoke-WebRequest -Uri "$address/healthz" -UseBasicParsing -TimeoutSec 3
            $ready = $health.StatusCode -eq 200
        } catch {
            $ready = $false
        }
        if (-not $ready) { Start-Sleep -Seconds 2 }
    } until ($ready -or (Get-Date) -ge $deadline)
    if (-not $ready) {
        throw 'Rewind did not become ready. Open the rewind container logs in Docker Desktop, then try Start Rewind again.'
    }

    $registration = Invoke-WebRequest -Uri "$address/register" -UseBasicParsing -TimeoutSec 5
    if ($registration.Content -match 'name="setup_token"') {
        # Docker can send these log lines through stderr on Windows PowerShell.
        $ErrorActionPreference = 'Continue'
        $logs = docker compose logs --no-color rewind 2>&1 | Out-String
        $ErrorActionPreference = 'Stop'
        $tokens = [regex]::Matches($logs, '\bREWIND SETUP TOKEN ([a-zA-Z0-9_-]+)')
        if ($tokens.Count -eq 0) {
            throw 'The setup code is missing from the Rewind logs. Restart the rewind container in Docker Desktop and run Start Rewind again.'
        }
        $token = $tokens[$tokens.Count - 1].Groups[1].Value
        Write-Host 'Keep this window off stream. Copy the setup code into your browser to create your administrator account.'
        Write-Host "Setup code: $token" -ForegroundColor Yellow
        $address += '/register'
    }
    Write-Host "Open Rewind at $address"
    Write-Host 'Keep Docker Desktop running. You can close this window once you have signed in.'
    Write-Host 'Keep this folder. It holds your videos, settings and database. Use this same launcher next time.'
    if (-not $NoBrowser) {
        Start-Process $address
    }
} catch {
    Write-Host $_.Exception.Message -ForegroundColor Red
    exit 1
} finally {
    $env:ML_IMAGE_SUFFIX = $originalImageSuffix
    Pop-Location
}
