package creators

import "testing"

func TestNormalizeSelectionsMinimumChannelCounts(t *testing.T) {
	channel1 := "8619efa5-6a46-48c2-a3dd-d8bf35985cc6"
	channel2 := "b78ef44f-7b4f-4bed-a1e5-296c0cbde5ca"
	tests := []struct {
		name     string
		channels []Selection
		minimum  int
		wantErr  bool
	}{
		{name: "new creator with zero channels", minimum: 0},
		{name: "new creator with one channel", channels: []Selection{{ID: channel1, UpdatedAt: "2026-10-11T01:41:40.457462Z"}}, minimum: 0},
		{name: "new creator with two channels", channels: []Selection{{ID: channel1, UpdatedAt: "2026-10-11T01:41:40.457462Z"}, {ID: channel2, UpdatedAt: "2026-10-11T01:41:40.457462Z"}}, minimum: 0},
		{name: "existing creator with zero channels", minimum: 1, wantErr: true},
		{name: "existing creator with one channel", channels: []Selection{{ID: channel1, UpdatedAt: "2026-10-11T01:41:40.457462Z"}}, minimum: 1},
		{name: "existing creator with two channels", channels: []Selection{{ID: channel1, UpdatedAt: "2026-10-11T01:41:40.457462Z"}, {ID: channel2, UpdatedAt: "2026-10-11T01:41:40.457462Z"}}, minimum: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := normalizeSelections(tt.channels, tt.minimum)
			if (err != nil) != tt.wantErr {
				t.Fatalf("normalizeSelections() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
