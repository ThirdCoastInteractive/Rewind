package download

import "testing"

func TestMetadataRefreshableSource(t *testing.T) {
	cases := []struct {
		src  string
		want bool
	}{
		{src: "https://www.youtube.com/watch?v=abc", want: true},
		{src: "http://example.com/video", want: true},
		{src: "  HTTPS://example.com/v ", want: true},
		{src: "upload://e985c9aa-e681-4a52-aa8b-80d752f262d2/file.mp4", want: false},
		{src: "stream://session/1", want: false},
		{src: "", want: false},
	}
	for _, tc := range cases {
		if got := metadataRefreshableSource(tc.src); got != tc.want {
			t.Errorf("metadataRefreshableSource(%q) = %v, want %v", tc.src, got, tc.want)
		}
	}
}
