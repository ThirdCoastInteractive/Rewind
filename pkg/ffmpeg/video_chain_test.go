package ffmpeg

import "testing"

func TestSplitFilterChainAcceptsUsefulFilters(t *testing.T) {
	t.Parallel()
	video, audio, err := SplitFilterChain(" hue=s=0, eq=contrast=1.2 , volume=0.5 ")
	if err != nil {
		t.Fatal(err)
	}
	if len(video) != 2 || video[0] != "hue=s=0" || video[1] != "eq=contrast=1.2" {
		t.Fatalf("video = %#v", video)
	}
	if len(audio) != 1 || audio[0] != "volume=0.5" {
		t.Fatalf("audio = %#v", audio)
	}
}

func TestSplitFilterChainRejectsUnsafeFilters(t *testing.T) {
	t.Parallel()
	for _, chain := range []string{
		"movie=file.mp4",
		"ass=filename=captions.ass",
		"hue=s=0;movie=x",
		"overlay",
		"geq=lum=p(X\\,Y)",
		"drawtext=textfile=/tmp/x",
		"hue=s=0, ,eq=contrast=1",
		"",
	} {
		if chain == "" {
			if _, _, err := SplitFilterChain(chain); err != nil {
				t.Fatalf("empty chain: %v", err)
			}
			continue
		}
		if _, _, err := SplitFilterChain(chain); err == nil {
			t.Fatalf("accepted %q", chain)
		}
	}
}
