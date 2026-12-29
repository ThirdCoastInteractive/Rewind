package mlcore

import (
	"fmt"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/pkg/captions"
)

const (
	// DefaultTargetTokens is a fallback cue-text budget when callers pass 0.
	// Production uses CueChunkTarget so the prompt fits num_ctx.
	DefaultTargetTokens = 8192
	// DefaultOverlapTokens repeats trailing cues so boundaries aren't lost.
	DefaultOverlapTokens = 1024
	// maxChunkSpanSeconds stops a multi-cue chunk before a cue ends more than
	// 15 minutes after that chunk's first cue start. One longer cue stays one chunk.
	maxChunkSpanSeconds = 900
	PromptVersion       = "context-v6-timeline"
	// contextBudget is Ollama num_ctx. 16k rejected full chunks because
	// EstimateTokens is byte-level, so one sequence still holds 32k.
	contextBudget = 32768
	predictTokens = 4096
	kvOverhead    = 512
)

// CueChunkTarget is the max cue-text bytes that still fit in ChatJSON with the
// given system prompt and extra user prefix (chunk header, retry guidance).
func CueChunkTarget(system string, extraUser int) int {
	if extraUser < 0 {
		extraUser = 0
	}
	n := contextBudget - predictTokens - kvOverhead - EstimateTokens(system) - extraUser
	if n < 1024 {
		return 1024
	}
	return n
}

func chatFits(system, user string) bool {
	return EstimateTokens(system)+EstimateTokens(user)+predictTokens+kvOverhead <= contextBudget
}

func userBudget(system string) int {
	n := contextBudget - predictTokens - kvOverhead - EstimateTokens(system)
	if n < 512 {
		return 512
	}
	return n
}

// trimUserToFit keeps ChatJSON inside num_ctx by shrinking the user message.
func trimUserToFit(system, user string) string {
	max := userBudget(system)
	if EstimateTokens(user) <= max {
		return user
	}
	if i := strings.IndexByte(user, '\n'); i >= 0 && i < 256 {
		header := user[:i+1]
		room := max - EstimateTokens(header)
		if room >= 256 {
			body := user[i+1:]
			if EstimateTokens(body) > room {
				body = body[:room]
				if j := strings.LastIndexByte(body, '\n'); j > room/2 {
					body = body[:j]
				}
			}
			return header + body
		}
	}
	if max > len(user) {
		return user
	}
	return user[:max]
}

// Cue is a transcript cue with a 1-based ID used in the model prompt.
type Cue struct {
	ID       int
	Start    float64
	End      float64
	Text     string
	Speaker  string
	Speakers []string
	Spans    []analysistimeline.SpeechSpan
}

type AudioEvidence struct {
	ID                   int
	Start, End           float64
	Kind                 string
	ScorePeak, ScoreMean float64
}

// PictureEvidence is one indexed-frame change or a stable-picture row.
type PictureEvidence struct {
	ID    int
	At    float64
	Kind  string
	Score float64
}

// Chunk is a slice of cues plus the prompt body sent to Ollama.
type Chunk struct {
	Cues           []Cue
	StartID        int
	EndID          int
	Text           string
	TokenCount     int
	Events         []AudioEvidence
	EventText      string
	Pictures       []PictureEvidence
	VisualText     string
	BudgetExceeded bool
}

// ChunkTimeline budgets audio event rows before splitting transcript cues.
// Each event midpoint is included in exactly one chunk even when cues overlap.
func ChunkTimeline(cues []Cue, events []AudioEvidence, pictures []PictureEvidence, target, overlap int) []Chunk {
	if target <= 0 {
		target = DefaultTargetTokens
	}
	if overlap < 0 {
		overlap = 0
	}
	if overlap >= target {
		overlap = target / 8
	}
	cueTarget := target
	var chunks []Chunk
	for attempt := 0; attempt < 16; attempt++ {
		chunks = ChunkCues(cues, cueTarget, overlap)
		assignChunkEvents(chunks, events)
		assignChunkPictures(chunks, pictures)
		maxTokens := 0
		for i := range chunks {
			chunks[i].TokenCount = EstimateTokens(chunks[i].Text) + EstimateTokens(chunks[i].EventText) + EstimateTokens(chunks[i].VisualText)
			if chunks[i].TokenCount > maxTokens {
				maxTokens = chunks[i].TokenCount
			}
		}
		if maxTokens <= target {
			return chunks
		}
		if len(chunks) == 1 && len(chunks[0].Cues) == 1 || cueTarget <= 1 {
			for i := range chunks {
				chunks[i].BudgetExceeded = chunks[i].TokenCount > target
			}
			return chunks
		}
		cueTarget -= maxTokens - target
		if cueTarget < 1 {
			cueTarget = 1
		}
	}
	for i := range chunks {
		chunks[i].BudgetExceeded = chunks[i].TokenCount > target
	}
	return chunks
}

func assignChunkEvents(chunks []Chunk, events []AudioEvidence) {
	used := make([]bool, len(events))
	for i := range chunks {
		chunks[i].Events = nil
		chunks[i].EventText = ""
	}
	for i := range chunks {
		lo, hi := chunks[i].Cues[0].Start, chunks[i].Cues[len(chunks[i].Cues)-1].End
		var lines []string
		for j, e := range events {
			mid := (e.Start + e.End) / 2
			if !used[j] && mid >= lo && (mid < hi || i == len(chunks)-1 && mid <= hi) {
				used[j] = true
				chunks[i].Events = append(chunks[i].Events, e)
				lines = append(lines, FormatEventLine(e))
			}
		}
		if len(lines) > 0 {
			chunks[i].EventText = "Audio evidence (separate from transcript; never treat as spoken words):\n" + strings.Join(lines, "\n")
		}
	}
	for j, e := range events {
		if used[j] || len(chunks) == 0 {
			continue
		}
		mid, pick, dist := (e.Start+e.End)/2, 0, 0.0
		for i, ch := range chunks {
			lo, hi := ch.Cues[0].Start, ch.Cues[len(ch.Cues)-1].End
			d := 0.0
			if mid < lo {
				d = lo - mid
			} else if mid > hi {
				d = mid - hi
			}
			if i == 0 || d < dist {
				pick, dist = i, d
			}
		}
		chunks[pick].Events = append(chunks[pick].Events, e)
		line := FormatEventLine(e)
		if chunks[pick].EventText == "" {
			chunks[pick].EventText = "Audio evidence (separate from transcript; never treat as spoken words):\n" + line
		} else {
			chunks[pick].EventText += "\n" + line
		}
	}
}

func FormatEventLine(e AudioEvidence) string {
	return fmt.Sprintf("[e%04d %s-%s kind=%s peak=%.3f mean=%.3f]", e.ID, formatTS(e.Start), formatTS(e.End), e.Kind, e.ScorePeak, e.ScoreMean)
}

func assignChunkPictures(chunks []Chunk, pictures []PictureEvidence) {
	used := make([]bool, len(pictures))
	for i := range chunks {
		chunks[i].Pictures = nil
		chunks[i].VisualText = ""
	}
	for i := range chunks {
		lo, hi := chunks[i].Cues[0].Start, chunks[i].Cues[len(chunks[i].Cues)-1].End
		var lines []string
		for j, p := range pictures {
			if !used[j] && p.At >= lo && (p.At < hi || i == len(chunks)-1 && p.At <= hi) {
				used[j] = true
				chunks[i].Pictures = append(chunks[i].Pictures, p)
				lines = append(lines, FormatPictureLine(p))
			}
		}
		if len(lines) > 0 {
			chunks[i].VisualText = "Picture evidence (not spoken words; not a description of the frame):\n" + strings.Join(lines, "\n")
		}
	}
	for j, p := range pictures {
		if used[j] || len(chunks) == 0 {
			continue
		}
		at, pick, dist := p.At, 0, 0.0
		for i, ch := range chunks {
			lo, hi := ch.Cues[0].Start, ch.Cues[len(ch.Cues)-1].End
			d := 0.0
			if at < lo {
				d = lo - at
			} else if at > hi {
				d = at - hi
			}
			if i == 0 || d < dist {
				pick, dist = i, d
			}
		}
		chunks[pick].Pictures = append(chunks[pick].Pictures, p)
		line := FormatPictureLine(p)
		if chunks[pick].VisualText == "" {
			chunks[pick].VisualText = "Picture evidence (not spoken words; not a description of the frame):\n" + line
		} else {
			chunks[pick].VisualText += "\n" + line
		}
	}
}

func FormatPictureLine(p PictureEvidence) string {
	return fmt.Sprintf("[v%04d %s kind=%s score=%.3f]", p.ID, formatTS(p.At), p.Kind, p.Score)
}

func FormatMatchLine(id int, at, sim float64, outside bool) string {
	return fmt.Sprintf("[v%04d %s kind=match sim=%.3f outside=%t]", id, formatTS(at), sim, outside)
}

// CuesFromCaptions assigns 1-based IDs.
func CuesFromCaptions(src []captions.Cue) []Cue {
	out := make([]Cue, 0, len(src))
	for _, c := range src {
		text := strings.TrimSpace(c.Text)
		if text == "" {
			continue
		}
		out = append(out, Cue{ID: len(out) + 1, Start: c.Start, End: c.End, Text: text})
	}
	return out
}

// EstimateTokens uses a conservative byte-level tokenizer upper bound, including cue labels.
// This prevents timestamps, unusual Unicode, or dense punctuation from overflowing context.
func EstimateTokens(s string) int {
	n := len(s)
	if n < 1 && s != "" {
		return 1
	}
	return n
}

// FormatCueLine is the per-cue prompt line: [c0001 00:00:01.000-00:00:04.200] text
func FormatCueLine(c Cue) string {
	speaker := ""
	if c.Speaker != "" {
		speaker = " speaker=" + c.Speaker
	} else if len(c.Speakers) > 0 && len(c.Spans) == 0 {
		speaker = " speaker=uncertain"
	}
	return fmt.Sprintf("[c%04d %s-%s%s] %s", c.ID, formatTS(c.Start), formatTS(c.End), speaker, analysistimeline.SpeechText(c.Text, c.Spans))
}

func formatTS(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	d := time.Duration(seconds * float64(time.Second))
	h := d / time.Hour
	d -= h * time.Hour
	m := d / time.Minute
	d -= m * time.Minute
	s := d / time.Second
	d -= s * time.Second
	ms := d / time.Millisecond
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, ms)
}

// ChunkCues splits cues into ~target-token windows with overlap. A single cue
// larger than target still becomes its own chunk. A chunk also stops before a
// cue whose end is more than maxChunkSpanSeconds after the chunk's first start.
// A single cue longer than that stays one chunk, same as an over-token cue.
func ChunkCues(cues []Cue, target, overlap int) []Chunk {
	if target <= 0 {
		target = DefaultTargetTokens
	}
	if overlap < 0 {
		overlap = 0
	}
	if overlap >= target {
		overlap = target / 8
	}
	if len(cues) == 0 {
		return nil
	}

	var chunks []Chunk
	start := 0
	for start < len(cues) {
		token := 0
		end := start
		for end < len(cues) {
			if end > start && cues[end].End-cues[start].Start > maxChunkSpanSeconds {
				break
			}
			lineTok := EstimateTokens(FormatCueLine(cues[end]))
			sep := 0
			if end > start {
				sep = 1
			}
			if end > start && token+sep+lineTok > target {
				break
			}
			token += sep + lineTok
			end++
			if token >= target {
				break
			}
		}
		if end <= start {
			end = start + 1
		}
		chunks = append(chunks, cueChunk(cues[start:end]))
		if end >= len(cues) {
			break
		}
		// Walk back from end until we have ~overlap tokens for the next start.
		next := end
		ov := 0
		for next > start+1 {
			next--
			ov += EstimateTokens(FormatCueLine(cues[next]))
			if ov >= overlap {
				break
			}
		}
		if next <= start {
			next = start + 1
		}
		start = next
	}
	return chunks
}

func cueChunk(cues []Cue) Chunk {
	var b strings.Builder
	for i, c := range cues {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(FormatCueLine(c))
	}
	return Chunk{
		Cues:       append([]Cue(nil), cues...),
		StartID:    cues[0].ID,
		EndID:      cues[len(cues)-1].ID,
		Text:       b.String(),
		TokenCount: EstimateTokens(b.String()),
	}
}

// splitEvidence partitions one existing chunk without introducing another
// overlap. Preserve the original cue and evidence IDs across both prompts.
func splitEvidence(ch Chunk) []Chunk {
	mid := len(ch.Cues) / 2
	parts := []Chunk{cueChunk(ch.Cues[:mid]), cueChunk(ch.Cues[mid:])}
	assignChunkEvents(parts, ch.Events)
	assignChunkPictures(parts, ch.Pictures)
	for i := range parts {
		parts[i].TokenCount += EstimateTokens(parts[i].EventText) + EstimateTokens(parts[i].VisualText)
	}
	return parts
}

// CueByID returns the cue with the given 1-based ID. Models often emit IDs
// relative to the current chunk (1..len) even when prompt labels start at c0500.
func CueByID(cues []Cue, id int) (Cue, bool) {
	for _, c := range cues {
		if c.ID == id {
			return c, true
		}
	}
	if id >= 1 && id <= len(cues) {
		return cues[id-1], true
	}
	return Cue{}, false
}

// DurationFromCues is the last cue end (or 0).
func DurationFromCues(cues []Cue) float64 {
	var max float64
	for _, c := range cues {
		if c.End > max {
			max = c.End
		}
	}
	return max
}
