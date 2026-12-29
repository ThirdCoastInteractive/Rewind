package clipjudge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const jevEndpoint = "https://api.typesafe.ai/v1/systemone"

// ErrInvalidResponse distinguishes malformed model output from failed requests.
var ErrInvalidResponse = errors.New("invalid provider judgment")

// Generator returns structured model output from a local Ollama chat adapter.
type Generator func(context.Context, string) (string, error)

// OllamaProvider sends one rubric request through the admitted local model.
type OllamaProvider struct {
	ModelName string
	Generate  Generator
	Repair    Generator
}

// NewOllamaProvider binds the local provider to an already admitted model.
func NewOllamaProvider(model string, generate Generator) *OllamaProvider {
	return &OllamaProvider{ModelName: strings.TrimSpace(model), Generate: generate}
}
func (p *OllamaProvider) Name() string  { return "ollama" }
func (p *OllamaProvider) Model() string { return p.ModelName }

// Evaluate judges all rubric items in one local model call.
func (p *OllamaProvider) Evaluate(ctx context.Context, c Candidate) (Result, error) {
	if p == nil || p.Generate == nil || p.ModelName == "" {
		return Result{}, fmt.Errorf("waiting_model: Ollama provider is unavailable")
	}
	prompt, err := requestPrompt(c)
	if err != nil {
		return Result{}, err
	}
	raw, err := p.Generate(ctx, prompt)
	if err != nil {
		return Result{}, err
	}
	result, err := parseResult([]byte(raw))
	if err != nil && p.Repair != nil {
		// Retry the rubric, not the invalid answer. The second call constrains
		// the response shape and scores the same evidence.
		raw, err = p.Repair(ctx, prompt+"\nReturn the schema's required value and confidence for each answer. Omit legends and probability distributions.")
		if err != nil {
			return Result{}, err
		}
		result, err = parseResult([]byte(raw))
	}
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrInvalidResponse, err)
	}
	result.Model = p.ModelName
	return result, nil
}

// OllamaRepairSchema constrains the small required response used to recover an
// invalid local judgment. The parser derives score legends and distributions.
func OllamaRepairSchema() map[string]any {
	object := func(properties map[string]any, required []string) map[string]any {
		return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	}
	unitNumber := map[string]any{"type": "number", "minimum": 0, "maximum": 1}
	properties := make(map[string]any)
	var required []string
	for _, question := range Questions() {
		field := question.Type
		value := unitNumber
		if field == "choice" {
			var options []string
			for option := range question.Criteria.(map[string]string) {
				options = append(options, option)
			}
			sort.Strings(options)
			value = map[string]any{"type": "string", "enum": options}
		}
		properties[question.Key] = object(map[string]any{field: value, "confidence": unitNumber}, []string{field, "confidence"})
		required = append(required, question.Key)
	}
	return object(map[string]any{"answers": object(properties, required)}, []string{"answers"})
}

// JevProvider sends one explicitly selected request to the official TypeSafe endpoint.
type JevProvider struct {
	ModelName string
	APIKey    string
	HTTP      *http.Client
}

// NewJevProvider creates the opt-in hosted provider. An empty key prevents requests.
func NewJevProvider(model, key string, client *http.Client) *JevProvider {
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	return &JevProvider{ModelName: strings.TrimSpace(model), APIKey: strings.TrimSpace(key), HTTP: client}
}
func (p *JevProvider) Name() string  { return "jev" }
func (p *JevProvider) Model() string { return p.ModelName }

type jevQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

// Evaluate calls the official endpoint and parses typed answers by question key.
func (p *JevProvider) Evaluate(ctx context.Context, c Candidate) (Result, error) {
	if p == nil || p.APIKey == "" {
		return Result{}, fmt.Errorf("waiting_model: TYPESAFE_API_KEY is required for Jev")
	}
	if p.ModelName == "" {
		return Result{}, fmt.Errorf("waiting_model: Jev model is empty")
	}
	questions := make(map[string]jevQuestion, len(Questions()))
	for _, q := range Questions() {
		questions[q.Key] = jevQuestion{Type: q.Type, Instructions: q.Instructions, Criteria: q.Criteria}
	}
	body := struct {
		State     Candidate              `json:"state"`
		Model     string                 `json:"model"`
		Questions map[string]jevQuestion `json:"questions"`
	}{c, p.ModelName, questions}
	encoded, err := json.Marshal(body)
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, jevEndpoint, bytes.NewReader(encoded))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	req.Header.Set("Content-Type", "application/json")
	client := p.HTTP
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("Jev request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return Result{}, fmt.Errorf("Jev request returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Result{}, err
	}
	var envelope struct {
		Model   string                     `json:"model"`
		Answers map[string]json.RawMessage `json:"answers"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return Result{}, fmt.Errorf("%w: decode Jev response: %w", ErrInvalidResponse, err)
	}
	result, err := parseJevAnswers(envelope.Answers)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrInvalidResponse, err)
	}
	if strings.TrimSpace(envelope.Model) == "" {
		return Result{}, fmt.Errorf("%w: Jev response omitted model identity", ErrInvalidResponse)
	}
	result.Model = strings.TrimSpace(envelope.Model)
	return result, nil
}

func requestPrompt(c Candidate) (string, error) {
	if c.End <= c.Start || c.Start < 0 || strings.TrimSpace(c.Transcript) == "" {
		return "", fmt.Errorf("invalid clip candidate evidence")
	}
	payload := struct {
		State     Candidate  `json:"state"`
		Questions []Question `json:"questions"`
	}{c, Questions()}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return `Evaluate the clip using only the provided transcript and explicit speaker attribution. Speaker labels are attribution metadata: a person named in the words is not a speaker unless the supplied attribution identifies them as one. The supplied speaker list is authoritative. Do not infer or invent speakers.

Return exactly one JSON object with this shape: {"answers": {"question_key": {typed answer}, ...}}. Include all 11 keys shown below exactly once. Do not omit keys, add keys, or return prose or markdown. Never make up a missing answer; if you cannot answer from the supplied transcript, return an error instead of an incomplete object.

For each noul question, return {"type":"noul","noul":0.0,"confidence":0.0}; both numbers must be probabilities from 0 to 1. For the hook score, return {"type":"score","score":0.0,"legend":{"0":"Weak or unclear opening","1":"Immediately clear and compelling opening"},"probabilities":{"0":1.0},"confidence":0.0}. Score is from 0 to 1; include the ordered-level legend and probabilities. For primary_type, return {"type":"choice","choice":"story","probabilities":{"story":1.0},"confidence":0.0}; use exactly one allowed choice: joke, story, reaction, explanation, argument, banter, demonstration, other. Include probabilities for the choice and confidence.

The complete answer keys and question types are: standalone (noul), payoff (noul), prior_context (noul), visual_dependence (noul), funny (noul), interesting (noul), surprising (noul), quotable (noul), argumentative (noul), hook (score), primary_type (choice). Answer funny from spoken words only; ignore laughter and audience reaction. ` + string(b), nil
}

func parseResult(raw []byte) (Result, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return Result{}, fmt.Errorf("decode judgment JSON: %w", err)
	}
	if len(object) == 0 {
		return Result{}, fmt.Errorf("judgment response is empty")
	}
	answersRaw, enveloped := object["answers"]
	if !enveloped {
		// Some local models return the complete keyed map directly. Accept it only
		// when the strict typed parser validates every required key and value.
		answersRaw, _ = json.Marshal(object)
	}
	var answers map[string]json.RawMessage
	if err := json.Unmarshal(answersRaw, &answers); err != nil {
		return Result{}, fmt.Errorf("decode judgment answers: %w", err)
	}
	return parseJevAnswers(answers)
}

type jevAnswer struct {
	Type          string             `json:"type"`
	Noul          json.RawMessage    `json:"noul"`
	Score         json.RawMessage    `json:"score"`
	Choice        string             `json:"choice"`
	Confidence    json.RawMessage    `json:"confidence"`
	Legend        map[string]string  `json:"legend"`
	Probabilities map[string]float64 `json:"probabilities"`
	Rationale     string             `json:"rationale"`
}

func parseJevAnswers(values map[string]json.RawMessage) (Result, error) {
	result := Result{Answers: make(map[string]Answer, len(values))}
	questions := make(map[string]Question, len(Questions()))
	for _, q := range Questions() {
		questions[q.Key] = q
	}
	// Models add a sibling confidence, or tuck a missed question under it.
	// An extra key is not a question. Confidence alone still fails below.
	foldExtraAnswers(values, questions)
	for key, raw := range values {
		q, ok := questions[key]
		if !ok {
			continue
		}
		var w jevAnswer
		if err := json.Unmarshal(raw, &w); err != nil {
			bare, ok := bareAnswer(q, raw)
			if !ok {
				return Result{}, fmt.Errorf("decode judgment %q: %w", key, err)
			}
			w = bare
		}
		// A local model sometimes omits type, puts a noul probability in score,
		// under the question key, or under true, or drops confidence. Confidence
		// alone is not that probability. An explicit type that disagrees is still rejected.
		if q.Type == "noul" {
			w.Noul = firstJSONNumber(w.Noul, w.Score, aliasNumber(raw, "value", "probability", key, "true"))
			if !jsonNumberPresent(w.Noul) {
				// Some responses express the answer as P(false). Confidence alone
				// still conveys no answer.
				if n, err := number(aliasNumber(raw, "false")); err == nil && unit(n) {
					w.Noul = json.RawMessage(strconv.FormatFloat(1-n, 'g', -1, 64))
				}
			}
		}
		if q.Type == "score" && !jsonNumberPresent(w.Score) {
			w.Score = aliasNumber(raw, key)
		}
		if q.Type == "choice" && strings.TrimSpace(w.Choice) == "" {
			if choice := aliasString(raw, key); choice != "" {
				w.Choice = choice
			} else if choice := aliasString(raw, "value"); choice != "" {
				w.Choice = choice
			}
		}
		if w.Type == "" && omittedTypeHasValue(q.Type, w) {
			w.Type = q.Type
		}
		if w.Type != q.Type {
			return Result{}, fmt.Errorf("judgment %q has type %q, want %q; %s", key, w.Type, q.Type, answerShape(raw))
		}
		a := Answer{Type: w.Type, Choice: w.Choice, Confidence: 0, Legend: w.Legend, Probabilities: w.Probabilities, Rationale: w.Rationale}
		switch q.Type {
		case "noul":
			n, err := number(w.Noul)
			if err != nil {
				return Result{}, fmt.Errorf("judgment %q has no numeric noul: %w; %s", key, err, answerShape(raw))
			}
			a.Score = n
			a.Confidence = statedConfidence(w.Confidence, n)
		case "score":
			n, err := number(w.Score)
			if err != nil {
				return Result{}, fmt.Errorf("judgment %q has no numeric score: %w; %s", key, err, answerShape(raw))
			}
			a.Score = n
			a.Confidence = statedConfidence(w.Confidence, a.Score)
			fillScoreScale(&a, q.Criteria)
			if len(a.Legend) == 0 || len(a.Probabilities) == 0 {
				return Result{}, fmt.Errorf("judgment %q has no score legend/probabilities; %s", key, answerShape(raw))
			}
		case "choice":
			if a.Choice == "" {
				return Result{}, fmt.Errorf("judgment %q has no choice probabilities; %s", key, answerShape(raw))
			}
			if len(a.Probabilities) == 0 {
				if allowed, ok := q.Criteria.(map[string]string); ok {
					if _, known := allowed[a.Choice]; known {
						a.Probabilities = map[string]float64{a.Choice: 1}
					}
				}
			}
			if len(a.Probabilities) == 0 {
				return Result{}, fmt.Errorf("judgment %q has no choice probabilities; %s", key, answerShape(raw))
			}
			a.Confidence = statedConfidence(w.Confidence, a.Probabilities[a.Choice])
		default:
			return Result{}, fmt.Errorf("unsupported question type %q", q.Type)
		}
		if err := repairAnswerProbabilities(&a, q); err != nil {
			return Result{}, fmt.Errorf("%w; %s", err, answerShape(raw))
		}
		if q.Type == "choice" {
			// A zero distribution is replaced above, so the fallback is that repaired mass.
			a.Confidence = statedConfidence(w.Confidence, a.Probabilities[a.Choice])
		}
		result.Answers[key] = a
	}
	if err := result.Validate(); err != nil {
		return Result{}, fmt.Errorf("invalid provider judgment: %w", err)
	}
	return result, nil
}

func omittedTypeHasValue(questionType string, w jevAnswer) bool {
	switch questionType {
	case "noul":
		return jsonNumberPresent(w.Noul)
	case "score":
		return jsonNumberPresent(w.Score)
	case "choice":
		return strings.TrimSpace(w.Choice) != ""
	default:
		return false
	}
}

func firstJSONNumber(values ...json.RawMessage) json.RawMessage {
	for _, raw := range values {
		if jsonNumberPresent(raw) {
			return raw
		}
	}
	return nil
}

func aliasNumber(raw json.RawMessage, keys ...string) json.RawMessage {
	obj := aliasObject(raw)
	for _, key := range keys {
		if jsonNumberPresent(obj[key]) {
			return obj[key]
		}
	}
	return nil
}

func aliasString(raw json.RawMessage, key string) string {
	var value string
	if json.Unmarshal(aliasObject(raw)[key], &value) != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func aliasObject(raw json.RawMessage) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	return obj
}

func jsonNumberPresent(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

func statedConfidence(raw json.RawMessage, defaultScore float64) float64 {
	n, err := number(raw)
	if err != nil {
		if !unit(defaultScore) {
			return 0
		}
		return defaultScore
	}
	return n
}

// foldExtraAnswers keeps a question that a model nested under an extra key
// such as confidence. A number or other non-object extra is ignored.
func foldExtraAnswers(values map[string]json.RawMessage, questions map[string]Question) {
	extras := make([]json.RawMessage, 0)
	for key, raw := range values {
		if _, ok := questions[key]; ok {
			continue
		}
		extras = append(extras, raw)
	}
	for _, extra := range extras {
		var nested map[string]json.RawMessage
		if json.Unmarshal(extra, &nested) != nil {
			continue
		}
		for key, raw := range nested {
			if _, ok := questions[key]; !ok {
				continue
			}
			if _, exists := values[key]; exists {
				continue
			}
			values[key] = raw
		}
	}
}

// bareAnswer accepts a noul number or boolean, a score number, or a choice
// string when the model skips the typed object.
func bareAnswer(q Question, raw json.RawMessage) (jevAnswer, bool) {
	switch q.Type {
	case "noul", "score":
		if _, err := number(raw); err != nil {
			return jevAnswer{}, false
		}
		w := jevAnswer{Type: q.Type}
		if q.Type == "noul" {
			w.Noul = raw
		} else {
			w.Score = raw
		}
		return w, true
	case "choice":
		var choice string
		if json.Unmarshal(raw, &choice) != nil || strings.TrimSpace(choice) == "" {
			return jevAnswer{}, false
		}
		return jevAnswer{Type: q.Type, Choice: strings.TrimSpace(choice)}, true
	default:
		return jevAnswer{}, false
	}
}

// repairAnswerProbabilities scales a usable distribution onto one. A zero
// total is not a distribution, so a score or known choice supplies one.
// Negative or non-finite weights are left for Validate.
func repairAnswerProbabilities(a *Answer, q Question) error {
	if a == nil {
		return fmt.Errorf("judgment %q is missing", q.Key)
	}
	total, usable := probabilityMass(a.Probabilities)
	if usable && total > 0 {
		a.Probabilities = normalizeAnswerProbabilities(a.Probabilities)
	} else if usable {
		a.Probabilities = nil
		switch q.Type {
		case "score":
			fillScoreScale(a, q.Criteria)
		case "choice":
			if choiceKnown(q, a.Choice) {
				a.Probabilities = map[string]float64{a.Choice: 1}
			}
		}
	}
	switch q.Type {
	case "score":
		if len(a.Legend) == 0 || len(a.Probabilities) == 0 {
			return fmt.Errorf("judgment %q has no score legend/probabilities", q.Key)
		}
	case "choice":
		if a.Choice == "" || len(a.Probabilities) == 0 {
			return fmt.Errorf("judgment %q has no choice probabilities", q.Key)
		}
	}
	return nil
}

func probabilityMass(in map[string]float64) (float64, bool) {
	total := 0.0
	for _, v := range in {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		total += v
	}
	if math.IsNaN(total) || math.IsInf(total, 0) {
		return 0, false
	}
	return total, true
}

func choiceKnown(q Question, choice string) bool {
	allowed, ok := q.Criteria.(map[string]string)
	if !ok || strings.TrimSpace(choice) == "" {
		return false
	}
	_, known := allowed[choice]
	return known
}

// normalizeAnswerProbabilities scales a nonnegative finite distribution onto
// one when the model ranks the choices but the weights do not already sum to
// one. Invalid values and a zero total stay unchanged so the caller can reject
// or replace them.
func normalizeAnswerProbabilities(in map[string]float64) map[string]float64 {
	if len(in) == 0 {
		return in
	}
	total := 0.0
	for _, v := range in {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return in
		}
		total += v
	}
	if math.IsNaN(total) || math.IsInf(total, 0) || total <= 0 || (total >= 0.99 && total <= 1.01) {
		return in
	}
	out := make(map[string]float64, len(in))
	for name, v := range in {
		out[name] = v / total
	}
	return out
}

// fillScoreScale supplies the question's own two-end legend when the model
// sends a score and omits the scale. The score itself still comes from the model.
func fillScoreScale(a *Answer, criteria any) {
	labels, ok := criteria.([]string)
	if !ok || len(labels) < 2 || a == nil {
		return
	}
	if len(a.Legend) == 0 {
		a.Legend = map[string]string{"0": labels[0], "1": labels[len(labels)-1]}
	}
	if len(a.Probabilities) == 0 && unit(a.Score) {
		a.Probabilities = map[string]float64{"0": 1 - a.Score, "1": a.Score}
	}
}

func answerShape(raw json.RawMessage) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || len(obj) == 0 {
		s := strings.TrimSpace(string(raw))
		if len(s) > 80 {
			s = s[:80]
		}
		return s
	}
	keys := make([]string, 0, len(obj))
	for key := range obj {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return "keys " + strings.Join(keys, ",")
}

func number(raw json.RawMessage) (float64, error) {
	if !jsonNumberPresent(raw) {
		return 0, fmt.Errorf("missing number")
	}
	var n float64
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, nil
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		if b {
			return 1, nil
		}
		return 0, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, fmt.Errorf("not a number")
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return n, err
}
