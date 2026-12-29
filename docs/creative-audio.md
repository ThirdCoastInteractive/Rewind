# Music and mix

Open **Creative → Music & mix** in a production. Use **Library** to attach archive footage, an existing audio bed, an upload or a take from another production. The editor can also read an archived recording by UUID. Edits leave source files intact.

## Organize and compare recordings

1. In **Recordings**, create a song. Select a source and choose **Link recording** to add a version. Each take can have a role, approval, creation time, duration and favorite flag.
2. Save a music prompt before linking a take. Keep the provider's original settings in the JSON field, including values that might change on reuse. Each save creates a separate revision. Selecting the revision before linking a recording preserves the association. This stores generation details and does not submit music to a provider.
3. Set **In** and **Length** in seconds to select a passage. To compare equivalent sections of two takes, choose B, enter B's start, then **Compare A/B**. The player switches at the same elapsed time and attenuates the louder take using the measured integrated loudness. **Find repeats** searches the selection for similar passages. A match compares energy and brightness at 250 ms resolution. Verify matches by ear.
4. In **Lyrics**, create a verse, chorus, bridge, spoken section or ad-lib. Keep performance direction in square brackets. The active selection supplies the section timing. Give repetitions the same repeat group and use **Update linked drafts** for shared edits. Accepted sections are skipped. **Repeat at selection** creates another draft.
5. **Align selection** sends up to 110 seconds and 1,000 words to the configured WhisperX alignment sidecar. Rewind stages the selection and up to 2.5 seconds of context at each edge in the shared downloads mount, then removes the temporary WAV after the request. Bracketed instructions are excluded. Check marked omissions, insertions, repeats and low-confidence words. The transcript comparison requires an existing transcript or one supplied with the request. It cannot establish that a name was mispronounced. Syllable boundaries are estimates based on vowel groups and local energy minima. Adjust word boundaries before saving.

## Inspect sound and timing

**Analyze** reads 0.1–600 seconds of audio. The waveform shows peak levels. The energy curve estimates intensity. Bright vertical lines mark downbeats. Seek on the waveform and set the in and out points to isolate a passage.

- FFmpeg measures integrated and short-term loudness, loudness range and true peak using its EBU R128 filter. Clipped-sample counts and stereo correlation use the downsampled signal. Check the rendered file again before delivery.
- Pulse and accent analysis runs in local 12-second windows. Tempo uses pulses per minute. An unknown meter stays at zero. Edit start, BPM, meter, denominator and offbeat fraction, then **Rebuild beats**. For 7/8 at a quarter-note tempo of 90, enter 180 pulses per minute, 7 beats and unit 8. Add another region on the next meter change. A swing value of 0.5 is straight.
- Section labels and event classes are provisional. Vocal entries use transcript cues, including spoken dialogue. **Suggested pacing** estimates shot lengths and camera movement from the energy and beat map. Rename sections, then **Save analysis**. The resulting map can be used by the storyboard and mixer. A short-term change of at least 6 LU between adjacent one-second readings triggers a warning when both readings exceed −65 LUFS.
- **Separate stems** processes up to 120 seconds. Frequency bands use stereo center/side extraction and filters. They overlap and contain other instruments. For instrument separation, choose **Local Demucs** when the web worker has the `demucs` executable on its path and `REWIND_DEMUCS_REPO` points to an absolute directory containing a compatible local `htdemucs` model repository. The action uses the installed repository and returns vocals, drums, bass and other WAV stems. It runs synchronously with a five-minute limit. Model installation is separate.

## Edit and render

**Add to mix** places a selection at the playhead. The mixer also accepts draggable recordings. Select a lane to adjust source in, duration, position, number of plays, fades, pitch, duration fit and gain. Click its waveform to set the playhead. Drag inside to move or drag the right edge of an unlooped clip to stretch it. **Crossfade to next** moves the following lane so its fade-in starts at the playhead. Split or trim outside fades. **Undo** steps back through lane changes in the current session. Use **Save mix** for durable revisions or **Save as new** for another cut.

Use the timeline zoom and drag the left edge to trim the start. Set **Drag right edge** to **trim** to shorten a clip without stretching it. **Time** switches the playhead between seconds, 48 kHz samples, frames, beats, bars and words. The adjacent buttons step by one unit. Selecting a sample or frame bypasses magnetic snapping.

Add gain points on the envelope graph. The expanded editor accepts clip-relative microseconds and decibels. For ducking, select the speech recording above, set its in point to the speech time corresponding to the start of the music clip, and click **Duck under selected speech**. Protected ranges use absolute speech-source times. The resulting envelope remains editable.

**Preview from here** renders up to 30 seconds. The optional automatic preview re-renders after changes to rack controls. Standard stretch uses FFmpeg rate conversion with tempo compensation. Studio stretch requires the Rubber Band filter. Listen for artifacts when stretching over 10%. **Render mix** creates a shared stereo 48 kHz take in MP3 or 16-bit PCM WAV. Use WAV to avoid encoder padding. A mix supports 24 lanes, 10 minutes of output and up to 30 minutes of combined input selections.

**Create Stitch lanes** initializes a new Stitch document from archive-linked sources. The editor carries over positions, trims, loops, gain, mute, solo, automation and selected lane markers. An unchanged recipe reopens the existing project and preserves subsequent edits. To include uploaded files, use **Library → Add to shared archive for Stitch**, then check the archive job. For rack effects, independent pitch, stretching or normalization, render first, archive the rendered take and place it in a fresh mix. Combine fades and automation into one curve when transferring editable Stitch lanes.

## MCP

Use `creative_inspect` to list productions and available actions. Send `creative_run` a `project_id`, an `action` and a `params` object. Each source is an item ID or an authorized archive UUID. Times are integers in microseconds unless stated otherwise. This example corrects a meter change and preserves the original recording.

```json
{
  "project_id": "<production UUID>",
  "action": "audio_analyze",
  "params": {
    "source": "take-a",
    "duration_us": 30000000,
    "tempo": [
      {"start_us": 0, "bpm": 180, "meter": 7, "unit": 8, "swing": 0.5},
      {"start_us": 14000000, "bpm": 90, "meter": 5, "unit": 4, "swing": 0.5}
    ]
  }
}
```

Use the returned markers in `audio_edit`. Rebase source timestamps to the mix timeline when the source selection starts elsewhere. This example splits an excerpt at sample 48,000 of the 48 kHz mix.

```json
{
  "project_id": "<production UUID>",
  "action": "audio_edit",
  "params": {
    "clips": [{"source": "take-a", "in_us": 3000000, "start_us": 0, "duration_us": 10000000}],
    "index": 0,
    "edit": "split",
    "sample": 48000
  }
}
```

Use `at_us` or a one-based `beat`, `bar` or `word` instead of `sample`. Pass `markers` or `words` for musical and transcript coordinates. Use `edit: "snap"` and `snap_us` for nearby candidates. Pass the returned `clips` to `audio_mix` for an inline MP3 preview, `audio_render` for a blob or `audio_stitch` for editable lanes. Set `format` to `wav` on `audio_render` for lossless audio.

Each clip accepts `fit_us`, `pitch` in semitones, `quality`, `gain_db`, `fade_in_us`, `fade_out_us`, `loops`, `solo`, `mute`, `volume` and ordered `effects`. A gain point uses `{"time_us": 0, "value": -6}`. An effect uses `{"kind": "compress", "value": 3}`.

| Effect kind | Value |
| --- | --- |
| `bass`, `treble` | −24 to 24 dB |
| `highpass`, `lowpass` | 20–20,000 Hz |
| `compress` | Ratio 1–20 |
| `limit` | −24 to 0 dB |
| `saturate` | Drive 1–10 |
| `delay`, `stutter` | 1–2,000 ms delay or 20–1,000 ms stutter |
| `reverb` | 0–1 |
| `tape_stop` | Final speed 0.25–0.99, one stop per clip |
| `reverse`, `center`, `side` | No value required |

Use `creative_apply` to persist returned data with a unique operation key and expected revision. Save analysis as `audio_map`, an editable recipe as `audio_mix`, reusable effects as `audio_preset` and rendered blobs as `music_take`. Include source IDs in `refs` for items already in the production. A `music_take` links to its `song` and `music_prompt` through `data.song` and `data.prompt`. A `lyric` holds section, group, text, source, start and end times and optional aligned words. Lock accepted material before handing off to another editor.
