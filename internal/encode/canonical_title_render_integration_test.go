//go:build integration

package encode

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestCanonicalTitleCardFrameHasVisibleText(t *testing.T) {
	ffmpegPath := toolPath(t, "ffmpeg")
	for _, tc := range []struct {
		name, text string
		legacy     json.RawMessage
	}{
		{"canonical-null", "Hello", json.RawMessage(`null`)},
		{"gothic-card", "The Show 09-14 Chapter 6: Fats, the Mixologist and Bestie Culture", json.RawMessage(`{"font":"UnifrakturCook","font_size":56,"bg_color":"#000000","text_color":"#f5f0e6","position":"center"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := stitch.Document{Version: 1, FPS: 30, Width: 1920, Height: 1080, Segments: []stitch.Segment{{ID: "card", Type: "title", Text: tc.text, DurationUS: 200000, Legacy: tc.legacy}}}
			snapshot, err := stitch.BuildRenderSnapshot(doc, stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
			if err != nil {
				t.Fatal(err)
			}
			cards, err := canonicalLegacySegments(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			card := cards[0]
			dir := t.TempDir()
			video := filepath.Join(dir, "card.mp4")
			frame := filepath.Join(dir, "card.png")
			command := ffmpeg.StitchCommand([]ffmpeg.Segment{{Type: ffmpeg.SegmentTitle, TitleDuration: 200 * time.Millisecond, Text: card.Text, Font: card.Font, FontSize: int(card.FontSize), TextColor: card.TextColor, BgColor: card.BgColor, Position: card.Position}}, []*ffmpeg.Transition{nil}, video, nil, nil, 1920, 1080)
			runTool(t, ffmpegPath, command.Build()...)
			runTool(t, ffmpegPath, "-hide_banner", "-loglevel", "error", "-y", "-i", video, "-frames:v", "1", frame)
			file, err := os.Open(frame)
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(file)
			file.Close()
			if err != nil {
				t.Fatal(err)
			}
			bright, black := 0, 0
			for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
				for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
					r, g, b, _ := img.At(x, y).RGBA()
					if r > 0x9000 && g > 0x8000 && b > 0x7000 {
						bright++
					}
					if r < 0x1000 && g < 0x1000 && b < 0x1000 {
						black++
					}
				}
			}
			if bright < 500 || black < 100000 {
				t.Fatalf("card lacks visible light text on black: bright=%d black=%d", bright, black)
			}
			if output := os.Getenv("REWIND_TEST_ARTIFACT_DIR"); output != "" {
				data, err := os.ReadFile(frame)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(output, tc.name+".png"), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
