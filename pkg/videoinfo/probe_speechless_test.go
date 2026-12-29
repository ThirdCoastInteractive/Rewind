package videoinfo

import "testing"

func TestSpeechlessAudio(t *testing.T) {
	if (*ProbeInfo)(nil).Speechless() {
		t.Fatal("nil probe")
	}
	if !(&ProbeInfo{Streams: []ProbeStream{{CodecType: "video"}}}).Speechless() {
		t.Fatal("video only")
	}
	silent := &ProbeInfo{Streams: []ProbeStream{{CodecType: "audio", CodecName: "aac", BitRate: "2278"}}}
	if !silent.Speechless() {
		t.Fatal("silent aac")
	}
	spoken := &ProbeInfo{Streams: []ProbeStream{{CodecType: "audio", BitRate: "128000"}}}
	if spoken.Speechless() {
		t.Fatal("spoken aac")
	}
	bodycam := &ProbeInfo{Streams: []ProbeStream{{CodecType: "audio", BitRate: "14975"}}}
	if bodycam.Speechless() {
		t.Fatal("body camera")
	}
	missing := &ProbeInfo{Streams: []ProbeStream{{CodecType: "audio"}}}
	if missing.Speechless() {
		t.Fatal("missing bitrate")
	}
	mixed := &ProbeInfo{Streams: []ProbeStream{{CodecType: "audio", BitRate: "2278"}, {CodecType: "audio", BitRate: "64000"}}}
	if mixed.Speechless() {
		t.Fatal("mixed streams")
	}
}
