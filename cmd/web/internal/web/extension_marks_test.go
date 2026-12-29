package web

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

func TestExtensionMarkRange(t *testing.T) {
	t.Parallel()

	broadcast := 1_000.0
	tests := []struct {
		name      string
		req       extensionMarkRequest
		broadcast *float64
		start     float64
		end       float64
		err       error
	}{
		{
			name:  "vod",
			req:   extensionMarkRequest{StartSeconds: 12, EndSeconds: 42},
			start: 12, end: 42,
		},
		{
			name:  "vod ignores live mark fields",
			req:   extensionMarkRequest{StartSeconds: 1, EndSeconds: 2, MarkedAtUnix: 9_000, BehindLiveSeconds: 4},
			start: 1, end: 2,
		},
		{
			name: "vod negative",
			req:  extensionMarkRequest{StartSeconds: -1, EndSeconds: 4},
			err:  errExtensionMarkNegative,
		},
		{
			name: "vod inverted",
			req:  extensionMarkRequest{StartSeconds: 8, EndSeconds: 3},
			err:  errExtensionMarkInverted,
		},
		{
			name: "vod empty",
			req:  extensionMarkRequest{StartSeconds: 8, EndSeconds: 8},
			err:  errExtensionMarkInverted,
		},
		{
			name:      "live explicit offsets win",
			req:       extensionMarkRequest{Live: true, StartSeconds: 12, EndSeconds: 42, MarkedAtUnix: 5_000},
			broadcast: &broadcast,
			start:     12, end: 42,
		},
		{
			name:      "live from the start of the file",
			req:       extensionMarkRequest{Live: true, StartSeconds: 0, EndSeconds: 30},
			broadcast: &broadcast,
			start:     0, end: 30,
		},
		{
			name:      "live thirty second window",
			req:       extensionMarkRequest{Live: true, MarkedAtUnix: 1_090, BehindLiveSeconds: 10},
			broadcast: &broadcast,
			start:     50, end: 80,
		},
		{
			name:      "live page window length",
			req:       extensionMarkRequest{Live: true, EndSeconds: 30, MarkedAtUnix: 1_090, BehindLiveSeconds: 10},
			broadcast: &broadcast,
			start:     50, end: 80,
		},
		{
			name:      "live end zero ignores start and uses the mark",
			req:       extensionMarkRequest{Live: true, StartSeconds: 12, MarkedAtUnix: 1_040},
			broadcast: &broadcast,
			start:     10, end: 40,
		},
		{
			name:      "live window clamps to zero",
			req:       extensionMarkRequest{Live: true, MarkedAtUnix: 1_010, BehindLiveSeconds: 5},
			broadcast: &broadcast,
			start:     0, end: 5,
		},
		{
			name:      "live mark before broadcast",
			req:       extensionMarkRequest{Live: true, MarkedAtUnix: 990},
			broadcast: &broadcast,
			err:       errExtensionMarkBeforeStart,
		},
		{
			name: "live mark without broadcast start",
			req:  extensionMarkRequest{Live: true, MarkedAtUnix: 1_100},
			err:  errExtensionMarkNoBroadcast,
		},
		{
			name:      "live mark time missing",
			req:       extensionMarkRequest{Live: true},
			broadcast: &broadcast,
			err:       errExtensionMarkTimeRequired,
		},
		{
			name: "live negative explicit range",
			req:  extensionMarkRequest{Live: true, StartSeconds: -2, EndSeconds: 4},
			err:  errExtensionMarkNegative,
		},
		{
			name: "live inverted explicit range",
			req:  extensionMarkRequest{Live: true, StartSeconds: 9, EndSeconds: 4, MarkedAtUnix: 1_100},
			err:  errExtensionMarkInverted,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := extensionMarkRange(tc.req, tc.broadcast)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.InDelta(t, tc.start, got.Start, 0.0001)
			require.InDelta(t, tc.end, got.End, 0.0001)
		})
	}
}

func TestBroadcastStartUnix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want float64
		ok   bool
	}{
		{name: "release wins", raw: `{"release_timestamp":100,"timestamp":200,"start_timestamp":300}`, want: 100, ok: true},
		{name: "zero release falls through", raw: `{"release_timestamp":0,"timestamp":200}`, want: 200, ok: true},
		{name: "null release then start", raw: `{"release_timestamp":null,"start_timestamp":50}`, want: 50, ok: true},
		{name: "missing", raw: `{}`},
		{name: "unusable", raw: `{"timestamp":"nope"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			info, err := videoinfo.NewVideoInfo([]byte(tc.raw))
			require.NoError(t, err)
			got, ok := broadcastStartUnix(info)
			require.Equal(t, tc.ok, ok)
			if ok {
				require.InDelta(t, tc.want, got, 0.0001)
			}
		})
	}
}

func TestExtensionMarkAllowed(t *testing.T) {
	t.Parallel()

	through := 12.5
	short := 12.0
	duration := int32(90)
	shorter := int32(12)

	require.Equal(t, extensionMarkWait, extensionMarkAllowed(true, nil, &duration, 10))
	require.Equal(t, extensionMarkWait, extensionMarkAllowed(true, &short, nil, 12.5))
	require.Equal(t, extensionMarkAllow, extensionMarkAllowed(true, &through, &shorter, 12.5))
	require.Equal(t, extensionMarkAllow, extensionMarkAllowed(true, &through, nil, 12))
	require.Equal(t, extensionMarkPast, extensionMarkAllowed(false, &through, &duration, 90.5))
	require.Equal(t, extensionMarkAllow, extensionMarkAllowed(false, nil, &duration, 90))
	require.Equal(t, extensionMarkWait, extensionMarkAllowed(false, nil, nil, 1_000))
}

func TestValidateExtensionMarkRequest(t *testing.T) {
	for _, tc := range []struct {
		name    string
		req     extensionMarkRequest
		wantErr bool
	}{
		{name: "valid", req: extensionMarkRequest{StartSeconds: 1, EndSeconds: 2}},
		{name: "negative delay", req: extensionMarkRequest{BehindLiveSeconds: -1}, wantErr: true},
		{name: "non finite range", req: extensionMarkRequest{StartSeconds: math.Inf(1)}, wantErr: true},
		{name: "too far future", req: extensionMarkRequest{MarkedAtUnix: float64(time.Now().Add(6 * time.Minute).Unix())}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateExtensionMarkRequest(tc.req)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestExtensionMarkResponseJSON(t *testing.T) {
	t.Parallel()

	start, end := 0.0, 30.0
	clip, err := json.Marshal(extensionMarkResponse{Status: "clip", ClipID: "abc", StartSeconds: &start, EndSeconds: &end})
	require.NoError(t, err)
	require.JSONEq(t, `{"status":"clip","clip_id":"abc","start_seconds":0,"end_seconds":30}`, string(clip))

	through := 12.5
	waiting, err := json.Marshal(extensionMarkResponse{Status: "waiting", PlayableThrough: &through, Reason: extensionMarkReasonCapture})
	require.NoError(t, err)
	require.JSONEq(t, `{"status":"waiting","playable_through":12.5,"reason":"capture has not reached this moment"}`, string(waiting))

	missing, err := json.Marshal(extensionMarkResponse{Status: "waiting", Reason: extensionMarkReasonLibrary})
	require.NoError(t, err)
	require.JSONEq(t, `{"status":"waiting","reason":"video is not in the library yet"}`, string(missing))
}
