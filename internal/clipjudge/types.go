// Package clipjudge evaluates bounded, transcript-grounded clip candidates.
package clipjudge

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

const RubricVersion = "clip-judgment-v1"

var ErrDisabled = errors.New("clip judgment is disabled")

// JudgedWindow reports whether clip judgment should score this window.
// Generated shorts qualify. User and MCP windows qualify because those are
// the exact cuts publication can name. Other windows are archive context.
func JudgedWindow(kind, origin string) bool {
	if kind == "short" {
		return true
	}
	return kind == "window" && (origin == "user" || origin == "mcp")
}

// Candidate contains only bounded transcript and speaker evidence for one window.
type Candidate struct {
	WindowID   string   `json:"window_id"`
	Start      float64  `json:"start"`
	End        float64  `json:"end"`
	Transcript string   `json:"transcript"`
	Speakers   []string `json:"speakers,omitempty"`
}

// Question is one typed atomic question for an evaluation provider.
type Question struct {
	Key          string `json:"key"`
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

// Answer stores normalized judgment values and provider probabilities.
type Answer struct {
	Type          string             `json:"type,omitempty"`
	Score         float64            `json:"score"`
	Confidence    float64            `json:"confidence"`
	Choice        string             `json:"choice,omitempty"`
	Criteria      map[string]float64 `json:"criteria,omitempty"`
	Legend        map[string]string  `json:"legend,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Rationale     string             `json:"rationale,omitempty"`
}

// Result is a validated set of atomic judgments for one candidate.
type Result struct {
	Answers map[string]Answer `json:"answers"`
	Model   string            `json:"model,omitempty"`
}

// Provider evaluates a candidate with the complete atomic rubric in one call.
type Provider interface {
	Name() string
	Model() string
	Evaluate(context.Context, Candidate) (Result, error)
}

// Questions returns the complete, stable rubric used for every candidate.
func Questions() []Question {
	noul := func(instructions, yes, no string) any { return map[string]string{"true": yes, "false": no} }
	return []Question{
		{Key: "standalone", Type: "noul", Instructions: "Is the current segment understandable on its own from its transcript alone?", Criteria: noul("", "It is clear without earlier context.", "It depends on earlier setup or unexplained references.")},
		{Key: "payoff", Type: "noul", Instructions: "Does the current segment contain a clear, complete beat or payoff?", Criteria: noul("", "It reaches a clear payoff or complete beat.", "It has no clear payoff or complete beat.")},
		{Key: "prior_context", Type: "noul", Instructions: "Does understanding the current segment require substantial prior context, based only on the transcript?", Criteria: noul("", "It depends on substantial earlier context.", "It can be understood without earlier context.")},
		{Key: "visual_dependence", Type: "noul", Instructions: "Does understanding the current segment depend on unseen visual information?", Criteria: noul("", "Important meaning is unavailable from the transcript.", "The transcript carries the meaning.")},
		{Key: "funny", Type: "noul", Instructions: "Is the spoken content funny based on its words alone? Ignore laughter and audience reaction.", Criteria: noul("", "The words themselves are clearly humorous.", "The words themselves are not clearly humorous.")},
		{Key: "interesting", Type: "noul", Instructions: "Is the segment interesting enough to hold a viewer's attention?", Criteria: noul("", "It has a strong point, development, or engaging detail.", "It is unlikely to hold attention.")},
		{Key: "surprising", Type: "noul", Instructions: "Does the segment contain a surprising turn or reveal?", Criteria: noul("", "There is a clear unexpected turn or reveal.", "There is no notable surprise.")},
		{Key: "quotable", Type: "noul", Instructions: "Does the segment contain a concise, memorable line that could be quoted?", Criteria: noul("", "It includes a distinctive memorable line.", "It has no especially quotable line.")},
		{Key: "argumentative", Type: "noul", Instructions: "Is the segment centered on an argument or disagreement?", Criteria: noul("", "A disagreement or argument is central.", "No argument or disagreement is central.")},
		{Key: "hook", Type: "score", Instructions: "Score the opening hook for immediate clarity and interest.", Criteria: []string{"Weak or unclear opening", "Immediately clear and compelling opening"}},
		{Key: "primary_type", Type: "choice", Instructions: "Choose the main kind of segment from the supplied transcript.", Criteria: map[string]string{"joke": "A joke or punchline", "story": "A narrative or anecdote", "reaction": "A reaction to something", "explanation": "An explanation or instruction", "argument": "A disagreement or debate", "banter": "Casual back-and-forth", "demonstration": "A demonstration or performance", "other": "None of the above"}},
	}
}

// Validate rejects missing, unexpected, non-finite, or out-of-range values.
func (r Result) Validate() error {
	if len(r.Answers) != len(Questions()) {
		return fmt.Errorf("expected %d atomic answers, got %d", len(Questions()), len(r.Answers))
	}
	questions := make(map[string]Question, len(Questions()))
	for _, q := range Questions() {
		questions[q.Key] = q
	}
	for key, a := range r.Answers {
		q, ok := questions[key]
		if !ok {
			return fmt.Errorf("unexpected judgment %q", key)
		}
		if a.Type != "" && a.Type != q.Type {
			return fmt.Errorf("%s returned type %q, want %q", key, a.Type, q.Type)
		}
		if !unit(a.Score) || !unit(a.Confidence) {
			return fmt.Errorf("%s score and confidence must be finite values in [0,1]", key)
		}
		if len(a.Rationale) > 1000 {
			return fmt.Errorf("%s rationale is too long", key)
		}
		if len(a.Criteria) > 16 || len(a.Probabilities) > 16 {
			return fmt.Errorf("%s has too many dimensions", key)
		}
		for name, v := range a.Criteria {
			if strings.TrimSpace(name) == "" || len(name) > 80 || !unit(v) {
				return fmt.Errorf("%s has invalid criterion", key)
			}
		}
		total := 0.0
		for name, v := range a.Probabilities {
			if strings.TrimSpace(name) == "" || len(name) > 80 || !unit(v) {
				return fmt.Errorf("%s has invalid probability", key)
			}
			total += v
		}
		if len(a.Probabilities) > 0 && (total < .99 || total > 1.01) {
			return fmt.Errorf("%s probabilities must sum to one", key)
		}
	}
	for key := range questions {
		if _, ok := r.Answers[key]; !ok {
			return fmt.Errorf("missing judgment %q", key)
		}
	}
	switch r.Answers["primary_type"].Choice {
	case "joke", "story", "reaction", "explanation", "argument", "banter", "demonstration", "other":
	default:
		return fmt.Errorf("primary_type has invalid choice")
	}
	if len(r.Answers["hook"].Legend) == 0 {
		return fmt.Errorf("hook is missing its score legend")
	}
	return nil
}

func unit(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1 }

// Features records union-based audio evidence around a candidate.
type Features struct {
	LaughSeconds              float64  `json:"laugh_seconds"`
	LaughSpeechOverlapSeconds float64  `json:"laugh_speech_overlap_seconds"`
	LaughSpeechRatio          float64  `json:"laugh_speech_ratio"`
	ReactionDelay             *float64 `json:"reaction_delay,omitempty"`
	EventKinds                []string `json:"event_kinds,omitempty"`
}

// Event is an audio-event interval relative to the video timeline.
type Event struct {
	Start, End           float64
	Kind                 string
	ScorePeak, ScoreMean float64
}

// Interval is a speech interval on the video timeline.
type Interval struct{ Start, End float64 }

// AudioFeatures computes laugh duration, overlap with speech, and reaction delay.
// Reaction onsets are bounded to the candidate and five seconds after it; laughs count only inside it.
func AudioFeatures(start, end float64, events []Event, speech []Interval) Features {
	if !validTime(start) || !validTime(end) || end <= start {
		return Features{}
	}
	laughs := make([]Interval, 0)
	reactions := make([]float64, 0)
	kinds := map[string]struct{}{}
	for _, e := range events {
		kind := strings.ToLower(strings.TrimSpace(e.Kind))
		if !validTime(e.Start) || !validTime(e.End) || e.End <= e.Start || e.End < start || e.Start > end+5 {
			continue
		}
		if kind != "laugh" && kind != "laughter" && kind != "reaction" && kind != "applause" {
			continue
		}
		kinds[kind] = struct{}{}
		if kind == "laugh" || kind == "laughter" {
			a, b := math.Max(start, e.Start), math.Min(end, e.End)
			if b > a {
				laughs = append(laughs, Interval{a, b})
			}
		}
		if e.Start >= start && e.Start <= end+5 {
			reactions = append(reactions, e.Start)
		}
	}
	laughs = merge(laughs)
	reactionSpeech := merge(clipIntervals(speech, math.Max(0, start-5), end+5))
	speech = merge(clipIntervals(speech, start, end))
	var laughSeconds, overlap float64
	for _, x := range laughs {
		laughSeconds += x.End - x.Start
		for _, s := range speech {
			overlap += math.Max(0, math.Min(x.End, s.End)-math.Max(x.Start, s.Start))
		}
	}
	var delay *float64
	if len(reactions) > 0 {
		sort.Float64s(reactions)
		for _, onset := range reactions {
			for _, s := range reactionSpeech {
				if s.End <= onset {
					d := onset - s.End
					if d <= 5 && (delay == nil || d < *delay) {
						delay = &d
					}
				}
			}
		}
	}
	ordered := make([]string, 0, len(kinds))
	for k := range kinds {
		ordered = append(ordered, k)
	}
	sort.Strings(ordered)
	var ratio float64
	if speechSeconds := intervalDuration(speech); speechSeconds > 0 {
		ratio = math.Min(1, overlap/speechSeconds)
	}
	return Features{LaughSeconds: laughSeconds, LaughSpeechOverlapSeconds: overlap, LaughSpeechRatio: ratio, ReactionDelay: delay, EventKinds: ordered}
}
func clipIntervals(in []Interval, start, end float64) []Interval {
	out := make([]Interval, 0, len(in))
	for _, x := range in {
		if !validTime(x.Start) || !validTime(x.End) || x.End <= x.Start {
			continue
		}
		a, b := math.Max(start, x.Start), math.Min(end, x.End)
		if b > a {
			out = append(out, Interval{a, b})
		}
	}
	return out
}
func merge(in []Interval) []Interval {
	if len(in) == 0 {
		return nil
	}
	sort.Slice(in, func(i, j int) bool { return in[i].Start < in[j].Start })
	out := []Interval{in[0]}
	for _, x := range in[1:] {
		last := &out[len(out)-1]
		if x.Start <= last.End {
			last.End = math.Max(last.End, x.End)
		} else {
			out = append(out, x)
		}
	}
	return out
}
func intervalDuration(in []Interval) float64 {
	var n float64
	for _, x := range in {
		n += x.End - x.Start
	}
	return n
}
func validTime(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }

// Score combines validated judgments with versioned fixed weights.
func Score(r Result, f Features) (float64, error) {
	if err := r.Validate(); err != nil {
		return 0, err
	}
	a := r.Answers
	weights := map[string]float64{"standalone": .17, "payoff": .14, "prior_context": .10, "visual_dependence": .07, "funny": .12, "interesting": .09, "surprising": .06, "quotable": .06, "argumentative": .03, "hook": .06, "laugh": .10}
	if a["primary_type"].Choice == "explanation" || a["primary_type"].Choice == "argument" || a["primary_type"].Choice == "demonstration" {
		weights["funny"] = .03
		weights["laugh"] = .03
		weights["standalone"] += .08
		weights["payoff"] += .06
		weights["interesting"] += .02
	}
	value := weights["standalone"]*a["standalone"].Score + weights["payoff"]*a["payoff"].Score + weights["prior_context"]*(1-a["prior_context"].Score) + weights["visual_dependence"]*(1-a["visual_dependence"].Score) + weights["funny"]*a["funny"].Score + weights["interesting"]*a["interesting"].Score + weights["surprising"]*a["surprising"].Score + weights["quotable"]*a["quotable"].Score + weights["argumentative"]*a["argumentative"].Score + weights["hook"]*a["hook"].Score + weights["laugh"]*f.LaughSpeechRatio
	if !unit(value) {
		return 0, fmt.Errorf("computed rank is invalid")
	}
	return math.Round(value*10000) / 10000, nil
}
