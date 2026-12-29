package ffmpeg

import "testing"

func TestFFmpegOp(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"-i", `C:\videos\secret.mp4`, "-vf", "scale=1920:1080", `D:\out\clip.mp4`}, "filter"},
		{[]string{"-y", "-i", "/downloads/a.mp4", "-f", "image2", "/tmp/frame.jpg"}, "image2"},
		{[]string{"-y", "-i", "/downloads/a.mp4", "/exports/clip.mp4"}, "mp4"},
		{[]string{"-hide_banner"}, "run"},
	}
	for _, tc := range cases {
		if got := ffmpegOp(tc.args); got != tc.want {
			t.Fatalf("ffmpegOp(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}
