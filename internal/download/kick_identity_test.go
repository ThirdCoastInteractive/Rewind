package download

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestSameKickBroadcast(t *testing.T) {
	const ivs = "ivs/v1/196233775518/TzFobmY7rFLd/2026/10/29/0/28/AFsoPzgGPMot"
	live := []byte(`{"id":"slug","channel_id":"3150403","timestamp":1793233721,"rewind_capture_id":"01a1850f-0708-7dd4-b1f4-35a4b309e0ac","formats":[{"url":"https://stream.kick.com/x/` + ivs + `/media/hls/byte-range-multivariant.m3u8"}]}`)
	vod := []byte(`{"id":"75e9fc9b-51fc-40a5-b8e9-d399e961f339","channel":{"id":3150403},"timestamp":1793233721,"manifest_url":"https://stream.kick.com/x/` + ivs + `/media/hls/master.m3u8"}`)
	if !sameKickBroadcast(kickBroadcastFrom("https://kick.com/kinocasinogaming/videos/01a1850f-0708-7dd4-b1f4-35a4b309e0ac", live), kickBroadcastFrom("https://kick.com/kinocasinogaming/videos/75e9fc9b-51fc-40a5-b8e9-d399e961f339", vod)) {
		t.Fatal("shared IVS broadcast did not match")
	}
	channelOnly := kickBroadcast{ChannelID: "3150403", Timestamp: 1793233721}
	if !sameKickBroadcast(channelOnly, kickBroadcast{ChannelID: "3150403", Timestamp: 1793233723}) {
		t.Fatal("channel and timestamp within 2s did not match")
	}
	if sameKickBroadcast(channelOnly, kickBroadcast{ChannelID: "3150403", Timestamp: 1793233724}) {
		t.Fatal("timestamp 3s away matched")
	}
	if sameKickBroadcast(channelOnly, kickBroadcast{ChannelID: "999", Timestamp: 1793233721}) {
		t.Fatal("different channel matched")
	}
	other := []byte(`{"id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","channel_id":"3150403","timestamp":1793239999,"formats":[{"url":"https://stream.kick.com/x/ivs/v1/196233775518/OTHER/2026/10/29/1/2/ZZZZZZZZZZZZ/media/hls/master.m3u8"}]}`)
	if sameKickBroadcast(kickBroadcastFrom("https://kick.com/kinocasinogaming/videos/01a1850f-0708-7dd4-b1f4-35a4b309e0ac", live), kickBroadcastFrom("https://kick.com/kinocasinogaming/videos/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", other)) {
		t.Fatal("different broadcast matched")
	}
	byCapture := kickBroadcast{CaptureID: "01a1850f-0708-7dd4-b1f4-35a4b309e0ac"}
	bySrc := kickBroadcast{Src: "https://kick.com/kinocasinogaming/videos/01a1850f-0708-7dd4-b1f4-35a4b309e0ac"}
	if !sameKickBroadcast(byCapture, bySrc) {
		t.Fatal("capture id in the source URL did not match")
	}
	if sameKickBroadcast(kickBroadcast{}, kickBroadcast{}) {
		t.Fatal("empty identities matched")
	}
}

func TestPickFinishedKickCapturePrefersLongerFile(t *testing.T) {
	const ivs = "ivs/v1/1/Ab/2026/10/29/0/1/Asset"
	info := []byte(`{"rewind_ivs_key":"` + ivs + `","channel_id":"7","timestamp":100}`)
	partial := kickRow{Src: "https://kick.com/c/videos/bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", Media: "file", Duration: 100, IngestOpen: true, VideoPath: "partial.mp4", Info: info}
	short := kickRow{Src: "https://kick.com/c/videos/short", Media: "file", Duration: 10, VideoPath: "short.mp4", Info: info}
	long := kickRow{ID: pgtype.UUID{Valid: true}, Src: "https://kick.com/c/videos/long", Media: "file", Duration: 90, VideoPath: "long.mp4", Info: info}
	metadata := kickRow{Src: "https://kick.com/c/videos/meta", Media: "metadata", Duration: 200, Info: info}
	got, ok := pickFinishedKickCapture(kickBroadcast{IVS: ivs}, []kickRow{partial, short, metadata, long})
	if !ok || got.Src != long.Src {
		t.Fatalf("picked %+v ok=%v", got, ok)
	}
}

func TestPreserveKickReuseFieldsKeepsCaptureID(t *testing.T) {
	previous := []byte(`{"rewind_capture_id":"01a1850f-0708-7dd4-b1f4-35a4b309e0ac","rewind_ivs_key":"ivs/v1/1/Ab/2026/10/29/0/1/Asset","title":"old"}`)
	next := []byte(`{"id":"75e9fc9b-51fc-40a5-b8e9-d399e961f339","rewind_capture_id":"75e9fc9b-51fc-40a5-b8e9-d399e961f339","title":"new"}`)
	got := kickBroadcastFrom("", preserveKickReuseFields(next, previous))
	if got.CaptureID != "01a1850f-0708-7dd4-b1f4-35a4b309e0ac" || got.IVS == "" {
		t.Fatalf("preserved identity = %+v", got)
	}
	if got.VideoID != "" && got.VideoID == got.CaptureID {
		t.Fatal("public vod id replaced the capture id")
	}
}
