package content

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

const (
	askPromptHitCap  = 25
	askPromptRuneCap = 8000
)

// AskHit is one search hit the ask prompt and citation list can see.
// join: map from analyzer.Hit.
type AskHit struct {
	Title    string
	Snippet  string
	Media    string
	Src      string
	VideoID  string
	StartSec float64
}

// AnalyzerCitation is one grounded excerpt. File media links at the player (?t= seconds, video-player.js); other media links at Src.
// join: same fields as templates.AnalyzerCitation.
type AnalyzerCitation struct {
	Title    string
	Snippet  string
	StartSec float64
	Href     string
}

// askChat is the local inference call. Tests replace it; production uses modelruntime.Chat.
var askChat = modelruntime.Chat

// CitationsFromHits maps file media to /videos/{id}?t= and every other medium to Src.
// Empty input returns an empty slice. Model failures do not drop these citations.
func CitationsFromHits(hits []AskHit) []AnalyzerCitation {
	out := make([]AnalyzerCitation, 0, len(hits))
	for _, hit := range hits {
		out = append(out, AnalyzerCitation{
			Title:    hit.Title,
			Snippet:  hit.Snippet,
			StartSec: hit.StartSec,
			Href:     citationHref(hit),
		})
	}
	return out
}

func citationHref(hit AskHit) string {
	if hit.Media == "file" && hit.VideoID != "" {
		return "/videos/" + url.PathEscape(hit.VideoID) + "?t=" + strconv.FormatFloat(hit.StartSec, 'f', 3, 64)
	}
	return hit.Src
}

// Answer asks the local agent model, using only the supplied hits (title, start, snippet).
// The prompt keeps at most 25 hits and about 8k runes. No tools. A model error is returned unchanged.
func Answer(ctx context.Context, question string, hits []AskHit) (string, error) {
	prompt := buildAskPrompt(question, hits)
	msg, err := askChat(ctx, modelruntime.ChatRequest{
		Model: runtimecfg.String(ctx, "agent.model"),
		Messages: []modelruntime.Message{{
			Role:    "user",
			Content: prompt,
		}},
		Stream: false,
		Options: map[string]any{
			"temperature": runtimecfg.Value(ctx, "agent.temperature"),
		},
	}, nil)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(msg.Content), nil
}

func buildAskPrompt(question string, hits []AskHit) string {
	if len(hits) > askPromptHitCap {
		hits = hits[:askPromptHitCap]
	}
	var b strings.Builder
	b.WriteString("Answer using only these excerpts. Do not invent quotes or timestamps.\nQuestion: ")
	b.WriteString(strings.TrimSpace(question))
	b.WriteString("\n")
	for _, hit := range hits {
		used := utf8.RuneCountInString(b.String())
		if used >= askPromptRuneCap {
			break
		}
		block := fmt.Sprintf("title: %s\nstart: %s\nsnippet: %s\n", hit.Title, strconv.FormatFloat(hit.StartSec, 'f', -1, 64), hit.Snippet)
		room := askPromptRuneCap - used
		runes := []rune(block)
		if len(runes) > room {
			block = string(runes[:room])
		}
		b.WriteString(block)
	}
	out := b.String()
	if utf8.RuneCountInString(out) > askPromptRuneCap {
		out = string([]rune(out)[:askPromptRuneCap])
	}
	return out
}
