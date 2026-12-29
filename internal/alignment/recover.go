package alignment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

// RecoverWord asks the local recognizer to find one disputed token without
// prompting it with the transcript. Both cuts must independently identify
// the occurrence and produce matching forced-alignment boundaries.
func (c Client) RecoverWord(ctx context.Context, path, word, before, after string, at float64) (Word, bool, error) {
	return c.RecoverWithContext(ctx, path, word, before, after, at, SpeechOptions{})
}

type SpeechOptions struct {
	CloseReads, Dialogue, Repeat bool
	PriorEnd                     float64
	PronunciationOnly            bool
	PairedWord                   bool
	BoundaryPhrase, EdgeWord     bool
}

func (c Client) RecoverWithContext(ctx context.Context, path, word, before, after string, at float64, opt SpeechOptions) (Word, bool, error) {
	var none Word
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	body, err := json.Marshal(map[string]any{"audio_path": path, "word": word, "at": at, "before": before, "after": after,
		"close_reads": opt.CloseReads, "dialogue": opt.Dialogue, "repeat": opt.Repeat, "prior_end": opt.PriorEnd, "pronunciation_only": opt.PronunciationOnly, "paired_word": opt.PairedWord,
		"boundary_phrase": opt.BoundaryPhrase, "edge_word": opt.EdgeWord})
	if err != nil {
		return none, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/recover-word", bytes.NewReader(body))
	if err != nil {
		return none, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := c.infer(client, req)
	if err != nil {
		return none, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return none, false, fmt.Errorf("speech verification returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Measurements []struct {
			Text           string
			Start, End     *float64
			Score          float64
			Separated      bool
			Context        []string
			IsolatedPrefix []string `json:"isolated_prefix"`
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&result); err != nil {
		return none, false, err
	}
	if len(result.Measurements) != 2 {
		return none, false, nil
	}
	for _, v := range result.Measurements {
		tokens := normalizedTokens(v.Text)
		if len(tokens) != 1 || strings.Trim(tokens[0], "'") != word || v.Start == nil || v.End == nil || v.Score < .45 || v.Score > 1 ||
			*v.Start < 0 || *v.End <= *v.Start || math.Abs(*v.Start-at) > 1.5 {
			return none, false, nil
		}
	}
	a, b := result.Measurements[0], result.Measurements[1]
	start, end := min(*a.Start, *b.Start), max(*a.End, *b.End)
	if math.Abs(*a.Start-*b.Start) > .1 || math.Abs(*a.End-*b.End) > .1 || min(*a.End, *b.End) <= max(*a.Start, *b.Start) || end-start > 1 || end-start < .06 {
		return none, false, nil
	}
	score := min(a.Score, b.Score)
	w := Word{Text: word, StartUS: int64(math.Round(start * 1e6)), EndUS: int64(math.Round(end * 1e6)), Score: &score, SourceMeasured: true}
	if len(a.Context) == 4 && len(b.Context) == 4 {
		var shared [4]string
		for i, token := range a.Context {
			if token == b.Context[i] && (token != word || opt.PairedWord && opt.Repeat) {
				shared[i] = token
			}
		}
		w.SpeechContext = &shared
		w.Separated = opt.Dialogue && a.Separated && b.Separated
		if opt.PriorEnd > 0 {
			if start <= opt.PriorEnd || math.Abs(start-at) > .28 || shared[1] != before || shared[1] == "" || shared[2] == "" {
				return none, false, nil
			}
		} else if opt.PairedWord && opt.Repeat && (before == "" || after == "") {
			// A repeat at a cue edge needs two shared anchors on the other
			// side. The caller checks these against the original phrase and
			// protects the other occurrence's measured interval.
			leading := before == "" && after != "" && shared[2] == after && shared[3] != "" && shared[3] != word
			trailing := after == "" && before != "" && shared[1] == before && shared[0] != "" && shared[0] != word
			if !leading && !trailing || math.Abs(start-at) > .5 {
				return none, false, nil
			}
		} else if opt.Repeat && (before == "" || after == "" || shared[1] != before || shared[2] != after || math.Abs(start-at) > .5) {
			return none, false, nil
		}
		if len(a.IsolatedPrefix) == 3 && len(b.IsolatedPrefix) == 3 {
			prefix := [3]string(a.IsolatedPrefix)
			if prefix == [3]string(b.IsolatedPrefix) && prefix[0] != "" && prefix[0] != word &&
				prefix[1] == shared[0] && prefix[2] == shared[1] && shared[0] != "" && shared[1] != "" {
				w.IsolatedPrefix = &prefix
			}
		}
	}
	if opt.Repeat && w.SpeechContext == nil {
		return none, false, nil
	}
	return w, true, nil
}
