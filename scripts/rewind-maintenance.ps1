function Invoke-RewindDocker {
    docker @args
    if ($LASTEXITCODE) { throw "Docker could not complete this operation. Check Docker Desktop and free disk space." }
}

function Invoke-RewindMaintenance([string]$Operation) {
    switch ($Operation) {
        'stop' { Invoke-RewindDocker compose stop }
        'diagnose' {
            Invoke-RewindDocker compose config --quiet
            Invoke-RewindDocker compose ps -a
            Invoke-RewindDocker info --format 'CPU count {{.NCPU}}. Docker memory {{.MemTotal}} bytes.'
            Get-PSDrive -PSProvider FileSystem | Format-Table Name, Free, Used
            Invoke-RewindDocker compose exec -T postgres pg_isready
        }
        'check' {
            $images = Invoke-RewindDocker compose config --images | Sort-Object -Unique
            foreach ($image in $images) {
                $details = Invoke-RewindDocker buildx imagetools inspect $image
                $digest = [regex]::Match(($details -join "`n"), '(?m)^Digest:\s+(sha256:[a-f0-9]+)').Groups[1].Value
                if (-not $digest) { throw 'Cannot check images. Verify your connection.' }
                $present = docker image ls --digests --no-trunc --format '{{.Digest}}' $image
                if ($present -contains $digest) { Write-Host "Current: $image" }
                else { Write-Host "Update available or image missing: $image" }
            }
        }
        'update' { Invoke-RewindDocker compose pull }
    }
}
