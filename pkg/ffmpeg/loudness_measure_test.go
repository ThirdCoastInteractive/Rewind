package ffmpeg

import "testing"

func TestParseEBUSummary(t *testing.T) {
	logs := `
[Parsed_ebur128_0 @ 0x1] t: 0.1    M: -20.1 S: -18.2     I: -22.3 LUFS       LRA: 3.2 LU
[Parsed_ebur128_0 @ 0x1] t: 1.1    M: -16.4 S: -15.0     I: -19.1 LUFS       LRA: 4.0 LU
Integrated loudness:
    I:         -19.4 LUFS
    Threshold: -29.4 LUFS
Loudness range:
    LRA:         4.2 LU
True peak:
    Peak:       -1.2 dBFS
`
	got, err := ParseEBUSummary(logs)
	if err != nil {
		t.Fatal(err)
	}
	if got.IntegratedLUFS != -19.4 || got.LoudnessRange != 4.2 || got.TruePeakDB != -1.2 {
		t.Fatalf("summary: %+v", got)
	}
	if len(got.ShortTermLUFS) != 2 || got.ShortTermLUFS[0] != -18.2 || got.ShortTermMax != -15 {
		t.Fatalf("short-term: %+v", got)
	}
}
