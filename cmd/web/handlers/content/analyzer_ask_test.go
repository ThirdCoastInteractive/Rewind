package content

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestCitationsFromHits(t *testing.T) {
	if got := CitationsFromHits(nil); len(got) != 0 {
		t.Fatalf("nil hits: %#v", got)
	}
	if got := CitationsFromHits([]AskHit{}); len(got) != 0 {
		t.Fatalf("empty hits: %#v", got)
	}
	got := CitationsFromHits([]AskHit{
		{
			Title: "On file", Snippet: "played", Media: "file",
			Src: "https://www.youtube.com/watch?v=abc", VideoID: "485e6617-2980-53ae-a5dc-7c1d8e016d72", StartSec: 12.5,
		},
		{
			Title: "Catalog only", Snippet: "listed", Media: "metadata",
			Src: "https://www.youtube.com/watch?v=cat", VideoID: "11111111-1111-1111-1111-111111111111", StartSec: 3,
		},
	})
	if len(got) != 2 {
		t.Fatalf("len %d", len(got))
	}
	if got[0].Href != "/videos/485e6617-2980-53ae-a5dc-7c1d8e016d72?t=12.500" {
		t.Fatalf("file href %q", got[0].Href)
	}
	if strings.Contains(got[0].Href, "youtube") {
		t.Fatalf("file media must use the player, got %q", got[0].Href)
	}
	if got[0].Title != "On file" || got[0].Snippet != "played" || got[0].StartSec != 12.5 {
		t.Fatalf("file citation %#v", got[0])
	}
	if got[1].Href != "https://www.youtube.com/watch?v=cat" {
		t.Fatalf("catalog href %q", got[1].Href)
	}
}

func TestBuildAskPromptOmitsHitsBeyond25(t *testing.T) {
	hits := make([]AskHit, 30)
	for i := range hits {
		hits[i] = AskHit{Title: "hit-" + itoa(i), Snippet: "snip", StartSec: float64(i), Src: "SECRETSRC", VideoID: "SECRETVIDEO"}
	}
	prompt := buildAskPrompt("what changed", hits)
	if !strings.Contains(prompt, "title: hit-0\n") || !strings.Contains(prompt, "title: hit-24\n") {
		t.Fatalf("missing an included hit:\n%s", prompt)
	}
	if strings.Contains(prompt, "hit-25") || strings.Contains(prompt, "hit-29") {
		t.Fatalf("kept a hit past 25:\n%s", prompt)
	}
	if strings.Contains(prompt, "SECRETSRC") || strings.Contains(prompt, "SECRETVIDEO") {
		t.Fatalf("prompt included non-excerpt fields:\n%s", prompt)
	}
	if !strings.Contains(prompt, "what changed") || !strings.Contains(prompt, "start: 24\n") || !strings.Contains(prompt, "snippet: snip\n") {
		t.Fatalf("prompt missing question, start, or snippet:\n%s", prompt)
	}
	if utf8.RuneCountInString(prompt) > askPromptRuneCap {
		t.Fatalf("runes %d", utf8.RuneCountInString(prompt))
	}

	huge := []AskHit{{Title: "wide", Snippet: strings.Repeat("你", 9000), StartSec: 1}}
	capped := buildAskPrompt("q", huge)
	if n := utf8.RuneCountInString(capped); n > askPromptRuneCap {
		t.Fatalf("capped runes %d", n)
	}
	if !utf8.ValidString(capped) {
		t.Fatal("prompt split a rune")
	}
}

func TestAnswerUsesLocalChat(t *testing.T) {
	prev := askChat
	t.Cleanup(func() { askChat = prev })
	var got modelruntime.ChatRequest
	askChat = func(ctx context.Context, in modelruntime.ChatRequest, onChunk func(modelruntime.Chunk) error) (modelruntime.Message, error) {
		got = in
		if onChunk != nil {
			t.Fatal("expected no stream callback")
		}
		return modelruntime.Message{Role: "assistant", Content: "  cited  "}, nil
	}
	hits := make([]AskHit, 30)
	for i := range hits {
		hits[i] = AskHit{Title: "hit-" + itoa(i), Snippet: "s", StartSec: float64(i)}
	}
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{
		"agent.model":       "qwen3.5:4b",
		"agent.temperature": 0.2,
	})
	answer, err := Answer(ctx, "what changed", hits)
	if err != nil {
		t.Fatal(err)
	}
	if answer != "cited" {
		t.Fatalf("answer %q", answer)
	}
	if got.Stream {
		t.Fatal("expected a non-streaming request")
	}
	if len(got.Tools) != 0 {
		t.Fatalf("tools %#v", got.Tools)
	}
	if got.Model != "qwen3.5:4b" {
		t.Fatalf("model %q", got.Model)
	}
	temp, ok := got.Options["temperature"].(float64)
	if !ok || temp != 0.2 {
		t.Fatalf("temperature %#v", got.Options["temperature"])
	}
	if len(got.Messages) != 1 || got.Messages[0].Role != "user" {
		t.Fatalf("messages %#v", got.Messages)
	}
	if strings.Contains(got.Messages[0].Content, "hit-25") || !strings.Contains(got.Messages[0].Content, "hit-24") {
		t.Fatalf("prompt cap not applied:\n%s", got.Messages[0].Content)
	}

	askChat = func(context.Context, modelruntime.ChatRequest, func(modelruntime.Chunk) error) (modelruntime.Message, error) {
		return modelruntime.Message{Content: "partial"}, errors.New("inference down")
	}
	answer, err = Answer(ctx, "what changed", hits[:1])
	if err == nil || err.Error() != "inference down" || answer != "" {
		t.Fatalf("answer %q err %v", answer, err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
