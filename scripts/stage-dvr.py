"""Prepare an optional fast-start checkpoint for a closed local Kick DVR.

Run on the host when native disk I/O is faster than the container mount.
The worker checks the result on its next ingest attempt. Never changes a master.
"""
import argparse
import hashlib
import json
import subprocess
from pathlib import Path
from uuid import UUID


def sample(path):
    size = path.stat().st_size
    unit = 1 << 20
    if size < 3 * unit:
        raise ValueError('DVR too short to stage')
    digest = hashlib.sha256()
    with path.open('rb') as stream:
        for offset in (0, size // 2, size - unit):
            stream.seek(offset)
            block = stream.read(unit)
            if len(block) != unit:
                raise ValueError('short source read')
            digest.update(block)
    return size, digest.hexdigest()


def probe(path):
    raw = subprocess.check_output(['ffprobe', '-v', 'error', '-show_entries',
        'stream=codec_type,codec_name,width,height:format=duration', '-of', 'json', str(path)])
    info = json.loads(raw)
    # The transport stream may list audio first. Our explicit mapping puts
    # the primary video first, retaining the order of the audio tracks.
    tracks = [s for kind in ('video', 'audio') for s in info['streams'] if s['codec_type'] == kind]
    return float(info['format']['duration']), tracks


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('recording', type=Path, help='the job spool recording directory')
    parser.add_argument('archive', type=Path, help='the video UUID directory')
    parser.add_argument('--finish', action='store_true', help='verify a completed native FFmpeg pass in the staging path')
    args = parser.parse_args()
    folder, archive = args.recording.resolve(), args.archive.resolve()
    job, video = UUID(folder.parent.name), UUID(archive.name)
    receipt = json.loads((folder / 'rewind-segment-capture.receipt').read_text(encoding='utf-8'))
    name = receipt['output_name']
    if (folder.name != 'recording' or receipt['state'] != 'closed' or receipt['version'] != 1
            or Path(name).name != name or not name.endswith('.mp4') or (folder / name).is_symlink()):
        raise ValueError('expected a completed recording')
    preview = archive / f'{video}.live-{job}.ts'
    temp = archive / f'.dvr-{job}.faststart.mp4'
    key = sample(folder / name)
    if preview.is_symlink() or key != sample(preview):
        raise ValueError('preview does not match completed spool')
    ready = archive / f'.dvr-{job}-{key[0]}-{key[1]}.ready.mp4'
    if temp.is_symlink() or ready.exists() or ready.is_symlink():
        raise ValueError('unsafe or existing checkpoint')
    if not args.finish:
        subprocess.run(['ffmpeg', '-nostdin', '-n', '-v', 'error', '-i', str(preview),
                        '-map', '0:v:0', '-map', '0:a?', '-c', 'copy', '-movflags', '+faststart', str(temp)], check=True)
    duration, streams = probe(preview)
    result, output = probe(temp)
    if not streams or output != streams or not abs(result - duration) <= 1 or sample(preview) != key:
        raise ValueError('remux failed stream or duration check')
    with temp.open('rb') as stream:
        header = stream.read(4096)
        if b'moov' not in header or b'mdat' in header:
            raise ValueError('missing fast-start metadata')
    temp.rename(ready)
    print(f'Staged {result:.3f}s for ingest in {ready}')


if __name__ == '__main__':
    main()
