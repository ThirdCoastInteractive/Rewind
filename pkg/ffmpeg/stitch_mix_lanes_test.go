package ffmpeg

import (
	"strings"
	"testing"
	"time"
)

func TestMixLanesLeaveAPlainStitchUnchanged(t *testing.T) {
	segs := []Segment{{Type: SegmentClip, Input: "a.mp4", Duration: time.Second, HasAudio: true}}
	plain := strings.Join(StitchCommandFPSStrict(segs, nil, "out.mp4", nil, nil, 320, 180, 30).Build(), "\n")
	empty := strings.Join(StitchCommandFPSStrict(segs, nil, "out.mp4", nil, nil, 320, 180, 30, WithMixLanes(nil)).Build(), "\n")
	if plain != empty {
		t.Fatal("empty mix lanes changed the stitch graph")
	}
	if strings.Contains(plain, "mixbed") || strings.Contains(plain, "mixout") {
		t.Fatalf("plain graph contains a mix lane: %s", plain)
	}
}

func TestMixLanesCompositePictureAndMixBed(t *testing.T) {
	segs := []Segment{{Type: SegmentClip, Input: "program.mp4", Duration: 2 * time.Second, HasAudio: true}}
	lanes := []MixLane{{
		Input:        "music.wav",
		Duration:     4 * time.Second,
		HasAudio:     true,
		AudioFilters: "volume=volume='pow(10\\,(-12.0000)/20)':eval=frame,bass=f=80.000:t=q:w=0.707:g=-3.000:enable='between(t\\,0.000000\\,2.000000)'",
	}, {
		Input:        "picture.mp4",
		SourceIn:     500 * time.Millisecond,
		Duration:     time.Second,
		At:           500 * time.Millisecond,
		HasVideo:     true,
		HasAudio:     true,
		X:            20,
		Y:            30,
		Width:        200,
		Height:       100,
		Opacity:      0.5,
		AudioFilters: "volume=-15.0000dB,equalizer=f=160.000:t=q:w=1.000:g=2.000",
	}}
	joined := strings.Join(StitchCommandFPSStrict(segs, nil, "out.mp4", nil, nil, 320, 180, 30, WithMixLanes(lanes)).Build(), " ")
	for _, want := range []string{
		"-i music.wav",
		"-i picture.mp4",
		"mixbed0",
		"volume=volume='pow(10\\,(-12.0000)/20)':eval=frame",
		"bass=f=80.000:t=q:w=0.707:g=-3.000:enable='between(t\\,0.000000\\,2.000000)'",
		"equalizer=f=160.000:t=q:w=1.000:g=2.000",
		"amix=inputs=3:duration=longest:normalize=0:dropout_transition=0",
		"overlay=x=20.000:y=30.000:eof_action=pass",
		"colorchannelmixer=aa=0.5000",
		"tpad=stop_mode=clone",
		"[mixa]",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(joined, "mixbed") && strings.Index(joined, "loudnorm") >= 0 && strings.Index(joined, "amix=inputs=3") > strings.Index(joined, "loudnorm") {
		t.Fatal("music was mixed after loudnorm")
	}
	if strings.Contains(joined, "sidechaincompress") {
		t.Fatal("an unducked bed was sidechained")
	}
}

func TestMixLaneSidechainUsesProgramKey(t *testing.T) {
	segs := []Segment{{Type: SegmentClip, Input: "program.mp4", Duration: 2 * time.Second, HasAudio: true}}
	lanes := []MixLane{{
		Input:    "music.wav",
		Duration: 2 * time.Second,
		HasAudio: true,
		Duck:     &MixDuck{Threshold: 0.03162, Ratio: 3.981, AttackMS: 10, ReleaseMS: 200},
	}, {
		Input:    "room.wav",
		Duration: 2 * time.Second,
		HasAudio: true,
	}}
	joined := strings.Join(StitchCommandFPSStrict(segs, nil, "out.mp4", nil, nil, 320, 180, 30, WithMixLanes(lanes)).Build(), " ")
	for _, want := range []string{
		"asplit=2[mixprog][mixkey0]",
		"sidechaincompress=threshold=0.03162:ratio=3.981:attack=10.0:release=200.0:makeup=1:knee=2.5:detection=rms:level_sc=1[mixduck0]",
		"[mixprog][mixduck0][mixbed1]amix=inputs=3",
		"loudnorm=I=-14:TP=-1:LRA=11",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q\n%s", want, joined)
		}
	}
	if strings.Index(joined, "amix=inputs=3") > strings.Index(joined, "loudnorm=I=-14") {
		t.Fatal("sidechain mix ran after loudnorm")
	}
}

func TestExportLoudnormOptionReplacesTheDefault(t *testing.T) {
	segs := []Segment{{Type: SegmentClip, Input: "program.mp4", Duration: time.Second, HasAudio: true}}
	custom := strings.Join(StitchCommandFPSStrict(segs, nil, "out.mp4", nil, nil, 320, 180, 30, WithExportLoudnorm(LoudnormFilter(-16, -2, 8))).Build(), " ")
	if !strings.Contains(custom, "loudnorm=I=-16:TP=-2:LRA=8") || strings.Contains(custom, ExportLoudnormFilter) {
		t.Fatalf("custom loudnorm: %s", custom)
	}
	same := LoudnormFilter(-14, -1, 11)
	if same != ExportLoudnormFilter {
		t.Fatalf("default targets changed the filter: %s", same)
	}
}
