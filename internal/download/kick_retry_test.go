package download

import (
	"os"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/videoinfo"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

func TestKickVODReuseRejectsClosedPrefix(t *testing.T) {
	const src = "https://kick.com/channel/videos/" + kickCaptureID
	incoming := kickBroadcastFrom(src, []byte(`{"duration":46115,"id":"`+kickCaptureID+`"}`))
	row := kickRow{Src: src, Media: "file", VideoPath: "archive.mp4", Duration: 12990}
	if _, ok := pickFinishedKickCapture(incoming, []kickRow{row}); ok {
		t.Fatal("closed DVR prefix was treated as the complete VOD")
	}
	through := 12990.0
	row.PlayableThrough, row.Duration = &through, 46115
	if _, ok := pickFinishedKickCapture(incoming, []kickRow{row}); ok {
		t.Fatal("metadata refresh hid incomplete playable media")
	}
	through = 46114.9
	if _, ok := pickFinishedKickCapture(incoming, []kickRow{row}); !ok {
		t.Fatal("verified complete archive not reused")
	}
}

func TestKickProbeCoverageNeedsCurrentFile(t *testing.T) {
	path := "archive.mp4"
	size := int64(1200)
	v := &db.Video{VideoPath: &path, FileSize: &size, ProbeData: &videoinfo.ProbeInfo{Format: videoinfo.ProbeFormat{Filename: path, Size: "1200", Duration: "46115.7"}}}
	if got, ok := kickProbeCoverage(v, path); !ok || got != 46115.7 {
		t.Fatalf("current probe = %v %v", got, ok)
	}
	size = 2500
	if _, ok := kickProbeCoverage(v, path); ok {
		t.Fatal("probe from a previous master accepted")
	}
}

func TestKickRetryNeverSwitchesBroadcast(t *testing.T) {
	const channel = "https://kick.com/channel"
	const src = channel + "/videos/" + kickCaptureID
	saved := []byte(`{"rewind_capture_id":"` + kickCaptureID + `","channel_id":"7","timestamp":100}`)
	same := &ytdlp.Info{IsLive: true, Raw: saved}
	other := &ytdlp.Info{IsLive: true, Raw: []byte(`{"rewind_capture_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","channel_id":"7","timestamp":200}`)}
	if got, err := kickRetryTarget(channel, src, saved, same); err != nil || got != channel {
		t.Fatalf("restarting the same live capture: %q %v", got, err)
	}
	for _, current := range []*ytdlp.Info{nil, other, {}} {
		if got, err := kickRetryTarget(channel, src, saved, current); err != nil || got != src {
			t.Fatalf("expected original VOD: %q %v", got, err)
		}
	}
	if _, err := kickRetryTarget(channel, channel, nil, other); err == nil {
		t.Fatal("unverified live retry was allowed to record another show")
	}
	for _, bad := range []string{channel, channel + "/videos/bogus", "https://other.test/channel/videos/" + kickCaptureID, "https://user@kick.com/channel/videos/" + kickCaptureID} {
		if _, ok := KickRecoveryURL(bad, nil); ok {
			t.Fatalf("invalid source accepted: %s", bad)
		}
	}
}

func TestOutstandingCaptureReceiptPreventsVacuum(t *testing.T) {
	dir := t.TempDir()
	if hasCaptureReceipt(dir) {
		t.Fatal("empty spool was held")
	}
	if err := os.WriteFile(filepath.Join(dir, "rewind-segment-capture.receipt"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if !hasCaptureReceipt(dir) {
		t.Fatal("unpublished receipt and recording would be removed")
	}
}
