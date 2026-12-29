# Disk-backed transition renders

Long transition chains can retain decoded frames across many branches of one
FFmpeg filter graph. Writing the final MP4 to disk does not bound those buffers.
`RunStitchExport` now materializes long paired video/audio transition prefixes
into job-local NUT files using FFV1 video and floating-point PCM audio. The final
pass still applies captions, effects, master audio, and the selected delivery
codec settings once.

The split occurs in the compiled filter graph at a normalized video boundary,
so it does not re-quantize the timeline. Source inputs consumed by each prefix
are removed from subsequent commands. Only the previous and current prefix
files need coexist; the job removes all scratch files on success or error.
Graphs with cross-boundary dependencies or no paired sound boundary remain
intact. Very short fades that produce an empty intermediate video also retain
their original graph behavior.

This trades disk I/O and temporary space for lower peak RAM. It is not a hard
per-process memory cap. Export worker concurrency and delivery quality settings
are unchanged. The export queue's `memory_limit_bytes` setting remains a minimum
free-memory admission check, not a runtime limit or a process killer.

Validation includes decoded frame/audio parity for mixed lanes, fractional
transitions, dense transitions, and short empty-prefix behavior. The opt-in Linux
`TestStitchTransitionMemory` comparison uses 24 clips at 640x360 with crossfades.
Enable it with `REWIND_MEMORY_BENCHMARK=1`; it reports the maximum FFmpeg resident
set for the original graph and disk-backed passes. Run against the worker's
FFmpeg version, since older workstation FFmpeg builds lack required filters.
