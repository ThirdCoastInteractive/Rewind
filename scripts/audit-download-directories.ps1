# Read-only archive audit. Writes reports only; never changes media or database rows.
[CmdletBinding()]
param(
    [string]$OutputDirectory
)

$ErrorActionPreference = 'Stop'
Set-Location (Split-Path -Parent $PSScriptRoot)
$archiveRoot = (Resolve-Path -LiteralPath 'bin/download').Path
if (-not $OutputDirectory) {
    $OutputDirectory = Join-Path (Get-Location) ('.cache/download-audit/' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
}
$started = (Get-Date).ToUniversalTime().ToString('o')

# Keep deleted rows in the inventory: a soft-deleted video is not a missing DB ID.
$sql = @'
BEGIN READ ONLY;
SET LOCAL statement_timeout = '30s';
SELECT jsonb_build_object(
    'id', id, 'title', title, 'deleted_at', deleted_at,
    'video_path', video_path, 'thumbnail_path', thumbnail_path
) FROM videos ORDER BY id;
COMMIT;
'@
$raw = @($sql | docker compose -f docker-compose.dev.yml exec -T postgres sh -c 'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"')
if ($LASTEXITCODE -ne 0) { throw 'Database inventory failed; no comparison produced.' }
$videos = @($raw | Where-Object { $_.StartsWith('{') } | ForEach-Object { $_ | ConvertFrom-Json })
if ($videos.Count -eq 0) { throw 'Database returned no video IDs; refusing to label the archive as extra.' }

$byID = @{}
$pathReferences = @{}
foreach ($video in $videos) {
    $byID[$video.id] = $video
    foreach ($path in @($video.video_path, $video.thumbnail_path)) {
        if ($path -and $path -match '^/downloads/([^/]+)/') {
            $folder = $Matches[1]
            if (-not $pathReferences.ContainsKey($folder)) { $pathReferences[$folder] = [Collections.Generic.HashSet[string]]::new() }
            [void]$pathReferences[$folder].Add($video.id)
        }
    }
}

$directories = @(Get-ChildItem -LiteralPath $archiveRoot -Directory -Force | Sort-Object Name)
$onDisk = @{}
$comparison = @(foreach ($directory in $directories) {
    $name = $directory.Name
    $onDisk[$name] = $true
    $parsed = [guid]::Empty
    $isID = [guid]::TryParseExact($name, 'D', [ref]$parsed)
    $video = $byID[$name]
    $refs = if ($pathReferences.ContainsKey($name)) { @($pathReferences[$name]) -join ';' } else { '' }
    $status = if (-not $isID) { 'non-video directory' }
        elseif ($video -and $video.deleted_at) { 'matching soft-deleted video' }
        elseif ($video) { 'matching video' }
        elseif ($refs) { 'no matching ID; referenced by another video' }
        else { 'no matching video ID' }
    [pscustomobject]@{
        Directory = $name
        Status = $status
        Title = if ($video) { $video.title } else { '' }
        ReferencedByVideoIDs = $refs
        LastWriteTimeUTC = $directory.LastWriteTimeUtc.ToString('o')
        IsReparsePoint = [bool]($directory.Attributes -band [IO.FileAttributes]::ReparsePoint)
        FullPath = $directory.FullName
    }
})
$extras = @($comparison | Where-Object { $_.Status -like 'no matching*' })
$special = @($comparison | Where-Object Status -eq 'non-video directory')
$softDeleted = @($comparison | Where-Object Status -eq 'matching soft-deleted video')
$missing = @($videos | Where-Object { -not $onDisk.ContainsKey($_.id) })

New-Item -ItemType Directory -Force -Path $OutputDirectory | Out-Null
function Write-AuditCSV($Rows, [string]$Name, [string]$EmptyHeader) {
    $target = Join-Path $OutputDirectory $Name
    if (@($Rows).Count) { $Rows | Export-Csv -LiteralPath $target -NoTypeInformation -Encoding utf8 }
    else { Set-Content -LiteralPath $target -Value $EmptyHeader -Encoding utf8 }
}
Write-AuditCSV $videos 'database-videos.csv' 'id,title,deleted_at,video_path,thumbnail_path'
Write-AuditCSV $comparison 'directory-comparison.csv' 'Directory,Status,Title,ReferencedByVideoIDs,LastWriteTimeUTC,IsReparsePoint,FullPath'
Write-AuditCSV $extras 'extra-directories.csv' 'Directory,Status,Title,ReferencedByVideoIDs,LastWriteTimeUTC,IsReparsePoint,FullPath'
Write-AuditCSV $special 'non-video-directories.csv' 'Directory,Status,Title,ReferencedByVideoIDs,LastWriteTimeUTC,IsReparsePoint,FullPath'
Write-AuditCSV $softDeleted 'soft-deleted-directories.csv' 'Directory,Status,Title,ReferencedByVideoIDs,LastWriteTimeUTC,IsReparsePoint,FullPath'
Write-AuditCSV $missing 'database-ids-without-directory.csv' 'id,title,deleted_at,video_path,thumbnail_path'
$summary = [ordered]@{
    started_utc = $started
    finished_utc = (Get-Date).ToUniversalTime().ToString('o')
    archive_root = $archiveRoot
    database_video_count = $videos.Count
    directory_count = $directories.Count
    matching_active_directories = @($comparison | Where-Object Status -eq 'matching video').Count
    matching_soft_deleted_directories = $softDeleted.Count
    extra_uuid_directories = $extras.Count
    extras_referenced_by_other_videos = @($extras | Where-Object ReferencedByVideoIDs -ne '').Count
    non_video_directories = $special.Count
    database_ids_without_directory = $missing.Count
    reports = (Resolve-Path -LiteralPath $OutputDirectory).Path
    note = 'No media or database rows changed. Missing directories may be normal for metadata-only or remote media. Extra folders require review, not automatic deletion. Database and filesystem inventories are sequential snapshots; active jobs may change them.'
}
$summary | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $OutputDirectory 'summary.json') -Encoding utf8
$summary | ConvertTo-Json
