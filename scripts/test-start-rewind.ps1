# Test an extracted copy. No Docker services, browser or real credentials are used.
$ErrorActionPreference = 'Stop'
$fixture = Join-Path ([IO.Path]::GetTempPath()) ("Rewind setup " + [guid]::NewGuid())
$root = Split-Path -Parent $PSScriptRoot
$held = @{}
$savedSuffix = $env:ML_IMAGE_SUFFIX
try {
    $null = New-Item -ItemType Directory -Path (Join-Path $fixture 'scripts') -Force
    foreach ($file in @('scripts/start-rewind.ps1', 'scripts/rewind-maintenance.ps1', '.env.example', 'docker-compose.yml','hwaccel.ml.yml')) {
        Copy-Item -LiteralPath (Join-Path $root $file) -Destination (Join-Path $fixture $file)
    }
    # Some ports may already belong to an unrelated service and become free
    # while waiting for the engine. Assert only on ports this test still owns.
    foreach ($candidate in 8080,8088,8181) {
        $busy = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, $candidate)
        try {
            $busy.ExclusiveAddressUse = $true
            $busy.Start()
            $held[$candidate] = $busy
        } catch [Net.Sockets.SocketException] { $busy.Stop() }
    }
    $env:ML_IMAGE_SUFFIX = $null
    $scenario = @{ commands = ''; pullError = $false; firstRun = $true; probes = 0; port = 0; gpu = $false; fail = $false }

    function docker {
        $global:LASTEXITCODE = 0
        switch ($args -join ' ') {
            'info --format {{.OSType}}' {
                $scenario.probes++
                if ($scenario.probes -eq 1) { $global:LASTEXITCODE = 1; return }
                return 'linux'
            }
            'compose version' { return }
            'compose config --quiet' { return }
            'compose ps -aq rewind-ml' { return 'fixture' }
            'inspect --format {{.Image}} fixture' { return 'test-image' }
            'run --rm --pull never --network none --gpus all --entrypoint nvidia-smi test-image --query-gpu=name --format=csv,noheader' { return }
            'info --format {{.Architecture}}' { return 'x86_64' }
            'compose pull' {
                $scenario.pullSuffix = $env:ML_IMAGE_SUFFIX
                $scenario.commands += 'pull '
                if ($scenario.pullError) { $global:LASTEXITCODE = 1 }
                return
            }
            'compose up -d' {
                $scenario.commands += 'up '
                $scenario.gpu = $env:ML_IMAGE_SUFFIX -eq '-cuda'
                if ($scenario.gpu -and $scenario.fail) { $global:LASTEXITCODE = 1; return }
                $settings = Get-Content -LiteralPath '.env' -Raw
                if ($settings -notmatch '(?m)^WEBSERVER_PORT=(\d+)\s*$') { throw 'Missing web port' }
                $scenario.port = $Matches[1]
                if ($held.ContainsKey([int]$scenario.port)) { throw 'Used a busy port' }
                return
            }
            'compose port rewind 8080' { return "127.0.0.1:$($scenario.port)" }
            'compose logs --no-color rewind' {
                if (!$scenario.firstRun) { throw 'Read logs after registration' }
                return "REWIND SETUP TOKEN old_fixture`nREWIND SETUP TOKEN new_fixture"
            }
            default {
                if (($args -join ' ') -like 'compose --env-file * config --quiet') { return }
                throw "Unexpected Docker command: $args"
            }
        }
    }
    function Invoke-WebRequest {
        param($Uri, [switch]$UseBasicParsing, $TimeoutSec)
        if ($Uri -eq "http://localhost:$($scenario.port)/healthz") { return @{StatusCode=200} }
        if ($Uri -ne "http://localhost:$($scenario.port)/register") { throw 'Wrong address' }
        if ($scenario.firstRun) { return @{Content='<input name="setup_token">'} }
        return @{Content='Registration closed'}
    }
    $launcher = Join-Path $fixture 'scripts/start-rewind.ps1'
    $output = & $launcher -NoBrowser 6>&1 | Out-String
    if ($output -notmatch 'Setup code: new_fixture' -or $output -match 'old_fixture' -or $output -notmatch '/register') { throw "Missing or stale setup code. $output" }
    $envPath = Join-Path $fixture '.env'
    $before = Get-Content -LiteralPath $envPath -Raw
    if ($before -notmatch 'REWIND_SETUP_PRESET=Recommended' -or $before -notmatch 'REWIND_SETUP_AGENT=false') { throw 'Wrong default onboarding answers' }
    $secrets = [regex]::Matches($before, '(?m)^(?:POSTGRES_PASSWORD|SESSION_SECRET|ENCRYPTION_KEY|VISION_TOKEN|DIARIZE_TOKEN|AUDIO_EVENTS_TOKEN)=([0-9a-f]{64})\r?$') | ForEach-Object { $_.Groups[1].Value }
    if (($secrets | Sort-Object -Unique).Count -ne 6 -or $before -notmatch '(?m)^REWIND_BIND_ADDRESS=127\.0\.0\.1\r?$') { throw 'Unsafe initial settings' }
    if (Get-Command docker.exe -ErrorAction SilentlyContinue) {
        & docker.exe compose --project-name rewind-launch-test --env-file $envPath -f (Join-Path $fixture 'docker-compose.yml') config --quiet
        if ($LASTEXITCODE) { throw 'Compose rejected the generated settings' }
    }
    $scenario.firstRun = $false
    $output = & $launcher -NoBrowser 6>&1 | Out-String
    if ($output -match 'Setup code:|/register' -or $before -cne (Get-Content -LiteralPath $envPath -Raw)) { throw 'Restart changed settings or leaked a code' }
    $scenario.commands = ''
    $scenario.pullError = $true
    $output = & $launcher -NoBrowser -Action update 6>&1 | Out-String
    if ($LASTEXITCODE -ne 1 -or $scenario.commands -ne 'pull ') { throw 'Failed download should stop the update before startup' }
    $scenario.commands = ''
    $scenario.pullError = $false
    $output = & $launcher -NoBrowser -Action update 6>&1 | Out-String
    if ($scenario.commands -ne 'pull up ' -or $output -notmatch 'Open Rewind at' -or $before -cne (Get-Content -LiteralPath $envPath -Raw)) { throw 'Update failed or changed settings' }
    $output = & $launcher -NoBrowser -Action gpu 6>&1 | Out-String
    if (-not $scenario.gpu) { throw "NVIDIA was not selected. $output" }
    $output = & $launcher -NoBrowser -Action update 6>&1 | Out-String
    if ($scenario.pullSuffix -ne '-cuda' -or -not $scenario.gpu -or $env:ML_IMAGE_SUFFIX) { throw 'Update lost the GPU selection or changed the host environment.' }
    $scenario.fail = $true
    $output = & $launcher -NoBrowser -Action start 6>&1 | Out-String
    if ($scenario.gpu -or $output -notmatch 'Returning to standard processing') { throw 'Expected CPU fallback' }
    $scenario.fail = $false
    $output = & $launcher -NoBrowser -Action gpu 6>&1 | Out-String
    $output = & $launcher -NoBrowser -Action cpu 6>&1 | Out-String
    if ($scenario.gpu -or $before -cne (Get-Content -LiteralPath $envPath -Raw)) { throw 'CPU selection changed the installation settings.' }
    $output = & $launcher -NoBrowser -Action limit -StorageTargetGB 12 6>&1 | Out-String
    $new=Get-Content -LiteralPath $envPath -Raw
    if ($new -notmatch 'REWIND_STORAGE_TARGET_GB=12' -or ($new -replace 'REWIND_STORAGE_TARGET_GB=\d+','') -cne ($before -replace 'REWIND_STORAGE_TARGET_GB=\d+','')) { throw 'Changing the storage limit changed unrelated settings' }
    Write-Output 'Launcher checks passed'
} finally {
    $env:ML_IMAGE_SUFFIX = $savedSuffix
    foreach ($busy in $held.Values) { $busy.Stop() }
    if ((Split-Path -Leaf $fixture) -match '^Rewind setup [0-9a-f-]{36}$' -and (Test-Path -LiteralPath $fixture)) {
        $resolved = (Resolve-Path -LiteralPath $fixture).Path
        if ((Split-Path -Parent $resolved) -eq ([IO.Path]::GetTempPath()).TrimEnd('\','/')) {
            Remove-Item -LiteralPath $resolved -Recurse -Force
        }
    }
}
