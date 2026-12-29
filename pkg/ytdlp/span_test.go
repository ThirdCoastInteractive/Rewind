package ytdlp

import "testing"

func TestYTDLPOp(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--version"}, "version"},
		{[]string{"--dump-single-json", "https://example.test/watch?v=secret"}, "info"},
		{[]string{"-o", "/spool/out.%(ext)s", "--write-info-json", "--write-subs", "https://example.test/v"}, "download"},
		{[]string{"--skip-download", "--write-comments", "-o", "/tmp/c", "https://example.test/v"}, "comments"},
		{[]string{"--skip-download", "--write-thumbnail", "https://example.test/v"}, "thumbnail"},
		{[]string{"--skip-download", "--flat-playlist", "https://example.test/playlist"}, "playlist"},
	}
	for _, tc := range cases {
		if got := ytdlpOp(tc.args); got != tc.want {
			t.Fatalf("ytdlpOp(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}
