package youtube

import (
	"strings"
	"testing"
)

func TestWithChaptersPreservesExistingChapterBlock(t *testing.T) {
	chapters := []Chapter{{Title: "Opening", StartSeconds: 0}, {Title: "Discussion", StartSeconds: 60}}
	block := "0:00 Opening\n1:00 Discussion"
	for _, description := range []string{
		block,
		"Description\n\n" + block,
		"Description\n\nChapters:\n" + block + "\n\nFull video: https://example.com/watch\n#show",
		strings.Repeat("x", maxDescription-len(block)-2) + "\n\n" + block,
	} {
		for _, input := range []string{description, strings.ReplaceAll(description, "\n", "\r\n")} {
			got, err := WithChapters(input, chapters)
			if err != nil || got != description {
				t.Fatalf("existing chapter list changed: got=%q err=%v", got, err)
			}
		}
	}
	got, err := WithChapters("Discussing 0:00 Opening\n1:00 Discussion elsewhere", chapters)
	if err != nil || !strings.HasSuffix(got, "\n\n"+block) {
		t.Fatalf("prose suppressed the chapter list: got=%q err=%v", got, err)
	}
	if _, err := WithChapters(strings.Repeat("x", maxDescription)+"\n"+block, chapters); err == nil {
		t.Fatal("existing chapter list bypassed the description length limit")
	}
}
