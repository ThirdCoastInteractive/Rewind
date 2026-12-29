> Historical design. Not the install or the running stack.

# Local range reuse

This proposal describes code-only support for verifying missing HLS ranges from
explicit local media files. It is not deployed or enabled in the released
image.

For a download job, the worker gives yt-dlp the per-user segment cache and the
single descriptor path `<segment-cache-root>/local-ranges.json`. The downloader
reads the descriptor only when that exact path is a regular file. The version 1
descriptor contains a `captures` array, each entry with `session_id`,
`rendition_id`, and explicit absolute source paths. This lets one user list
multiple captures without applying one capture's sources to another. Rewind
does not search directories or enumerate media files. The cache root is scoped
to the authenticated user for the job.

Use the pinned development image's read-only inspector to generate an entry
from an explicit yt-dlp `.info.json` and source path:

```sh
docker compose -f docker-compose.dev.yml exec -T rewind \
  /opt/ytdlp/bin/python /opt/ytdlp/inspect_local_ranges.py \
  --info /downloads/<video-id>/info.json \
  --source /downloads/<video-id>/recording.ts
```

It refuses to guess when the info file lacks the selected format URL. Add its
output entry to the user's descriptor in the development segment cache root.

The descriptor's paths are candidate inputs, not trusted offsets or proof.
Verification requires cached original segment bytes as packet anchors. FFmpeg
stream-copies a local source and compares canonical packet frame hashes for
H.264 and AAC. Recovery requires exactly one video and one audio stream,
unambiguous matching anchors, stable packet cadence, continuous timestamps, and
playlist-aligned segment boundaries. Variable or insufficient cadence is
rejected. A run of consecutive missing segments can be split in one FFmpeg
pass; each reconstructed segment is checked again for packet hashes,
timestamps, keyframe boundary, and playlist duration. The verified source hash
and per-segment proof are persisted in that capture's cache directory.

Malformed descriptors, source/output collisions, changed sources, ambiguous
anchors, conflicting evidence, or intervals that cannot be proven fail before
the downloader requests missing media segment bodies. Existing recordings
without cached anchors cannot be imported automatically: the original
authenticated segment cache is necessary to establish proof. Supplied
timestamps, byte positions, or sequence numbers do not establish a mapping.
Reconstructed segments need no network fetch for their own segment bodies;
other unresolved gaps outside the source's provable coverage can still use the
normal provider request path.
