package clipjudge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestJevRequestContractAndTypedAnswers(t *testing.T) {
	var request map[string]json.RawMessage
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != jevEndpoint {
			t.Fatalf("URL=%q", r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Fatal("missing bearer auth")
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("wrong content type")
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Fatal(err)
		}
		answers := map[string]any{}
		for _, q := range Questions() {
			switch q.Type {
			case "noul":
				answers[q.Key] = map[string]any{"type": "noul", "noul": .7}
			case "choice":
				answers[q.Key] = map[string]any{"type": "choice", "choice": "story", "confidence": .8, "probabilities": map[string]float64{"story": 1}}
			case "score":
				answers[q.Key] = map[string]any{"type": "score", "score": .7, "confidence": .8, "legend": map[string]string{"0": "Weak/unclear opening", "1": "Immediately clear and compelling opening"}, "probabilities": map[string]float64{"0": .3, "1": .7}}
			}
		}
		return jsonResponse(t, map[string]any{"model": "jev-1.13.0", "answers": answers}), nil
	})}
	p := NewJevProvider("jev-latest", "secret", client)
	result, err := p.Evaluate(context.Background(), Candidate{WindowID: "w", Start: 2, End: 10, Transcript: "Speaker 1: Hello."})
	if err != nil {
		t.Fatal(err)
	}
	if result.Model != "jev-1.13.0" || result.Answers["primary_type"].Choice != "story" || result.Answers["hook"].Legend["1"] == "" {
		t.Fatalf("result=%+v", result)
	}
	var payload struct {
		State     Candidate `json:"state"`
		Model     string    `json:"model"`
		Questions map[string]struct {
			Type         string          `json:"type"`
			Instructions string          `json:"instructions"`
			Criteria     json.RawMessage `json:"criteria"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(request["state"], &payload.State); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request["model"], &payload.Model); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request["questions"], &payload.Questions); err != nil {
		t.Fatal(err)
	}
	if payload.Model != "jev-latest" || len(payload.Questions) != len(Questions()) {
		t.Fatalf("bad request model=%q count=%d", payload.Model, len(payload.Questions))
	}
	if payload.Questions["primary_type"].Type != "choice" || payload.Questions["hook"].Type != "score" || payload.Questions["funny"].Type != "noul" {
		t.Fatalf("bad typed questions: %+v", payload.Questions)
	}
	var hook []string
	if err := json.Unmarshal(payload.Questions["hook"].Criteria, &hook); err != nil || len(hook) != 2 {
		t.Fatalf("hook criteria must be ordered levels: %s (%v)", payload.Questions["hook"].Criteria, err)
	}
	var funny map[string]string
	if err := json.Unmarshal(payload.Questions["funny"].Criteria, &funny); err != nil || funny["true"] == "" || funny["false"] == "" {
		t.Fatalf("noul criteria must describe true and false: %s (%v)", payload.Questions["funny"].Criteria, err)
	}
	if !strings.Contains(payload.Questions["funny"].Instructions, "Ignore laughter") {
		t.Fatal("funny question must exclude laughter")
	}

}

func jsonResponse(t *testing.T, value any) *http.Response {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw)))}
}

func TestJevMissingKeyDoesNotMakeRequest(t *testing.T) {
	called := false
	p := NewJevProvider("jev-latest", "", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("unexpected network")
	})})
	_, err := p.Evaluate(context.Background(), Candidate{Start: 0, End: 1, Transcript: "Hi"})
	if err == nil || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}

func TestLocalParserNormalizesHookProbabilities(t *testing.T) {
	wire := map[string]any{}
	for _, q := range Questions() {
		switch q.Type {
		case "noul":
			wire[q.Key] = map[string]any{"type": "noul", "noul": 0.5, "confidence": 0.5}
		case "score":
			wire[q.Key] = map[string]any{"type": "score", "score": 0.5, "confidence": 0.5, "legend": map[string]string{"0": "Weak", "1": "Strong"}, "probabilities": map[string]float64{"0": 0.4, "1": 0.4}}
		case "choice":
			wire[q.Key] = map[string]any{"type": "choice", "choice": "story", "confidence": 0.5, "probabilities": map[string]float64{"story": 0.2, "joke": 0.2}}
		}
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseResult(raw)
	if err != nil {
		t.Fatalf("non-unit probabilities rejected: %v", err)
	}
	hook := got.Answers["hook"].Probabilities
	if math.Abs(hook["0"]-0.5) > 1e-9 || math.Abs(hook["1"]-0.5) > 1e-9 {
		t.Fatalf("hook probabilities = %v", hook)
	}
	kind := got.Answers["primary_type"].Probabilities
	if math.Abs(kind["story"]-0.5) > 1e-9 || math.Abs(kind["joke"]-0.5) > 1e-9 {
		t.Fatalf("choice probabilities = %v", kind)
	}
	wire["confidence"] = 0.4
	wire["hook"] = map[string]any{"type": "score", "score": 0.25, "legend": map[string]string{"0": "Weak", "1": "Strong"}, "probabilities": map[string]float64{"0": 0, "1": 0}}
	delete(wire, "standalone")
	wire["note"] = map[string]any{"standalone": map[string]any{"true": true, "confidence": 0.6}}
	raw, err = json.Marshal(map[string]any{"answers": wire})
	if err != nil {
		t.Fatal(err)
	}
	got, err = parseResult(raw)
	if err != nil {
		t.Fatalf("extra confidence and zero hook rejected: %v", err)
	}
	hook = got.Answers["hook"].Probabilities
	if math.Abs(hook["0"]-0.75) > 1e-9 || math.Abs(hook["1"]-0.25) > 1e-9 || got.Answers["hook"].Confidence != 0.25 {
		t.Fatalf("repaired hook = %+v", got.Answers["hook"])
	}
	if got.Answers["standalone"].Score != 1 || got.Answers["standalone"].Confidence != 0.6 {
		t.Fatalf("nested standalone = %+v", got.Answers["standalone"])
	}
	if _, ok := got.Answers["confidence"]; ok {
		t.Fatal("confidence was stored as a judgment")
	}
	wire["standalone"] = map[string]any{"type": "noul", "noul": 0.5, "confidence": 0.5}
	delete(wire, "confidence")
	delete(wire, "note")
	wire["funny"] = true
	wire["primary_type"] = map[string]any{"type": "choice", "value": "banter", "probabilities": map[string]float64{"banter": 0, "joke": 0}}
	raw, err = json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	got, err = parseResult(raw)
	if err != nil {
		t.Fatalf("bare noul and choice value rejected: %v", err)
	}
	if got.Answers["funny"].Score != 1 || got.Answers["primary_type"].Choice != "banter" || got.Answers["primary_type"].Probabilities["banter"] != 1 {
		t.Fatalf("bare funny / choice value = %+v %+v", got.Answers["funny"], got.Answers["primary_type"])
	}
	wire["funny"] = map[string]any{"type": "noul", "noul": 0.5, "confidence": 0.5}
	wire["primary_type"] = map[string]any{"type": "choice", "choice": "story", "confidence": 0.5, "probabilities": map[string]float64{"story": 1}}
	wire["hook"] = map[string]any{"type": "score", "score": 0.5, "confidence": 0.5, "legend": map[string]string{"0": "Weak", "1": "Strong"}, "probabilities": map[string]float64{"0": -0.2, "1": 1.2}}
	raw, err = json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = parseResult(raw); err == nil || !strings.Contains(err.Error(), "invalid provider judgment") {
		t.Fatalf("negative probabilities err=%v", err)
	}
}

func TestValidateRejectsInvalidAndMissingValues(t *testing.T) {
	r := validResult()
	delete(r.Answers, "hook")
	if err := r.Validate(); err == nil {
		t.Fatal("missing answer accepted")
	}
	r = validResult()
	a := r.Answers["funny"]
	a.Score = 1.1
	r.Answers["funny"] = a
	if err := r.Validate(); err == nil {
		t.Fatal("out of range score accepted")
	}
	r = validResult()
	r.Answers["unknown"] = Answer{}
	if err := r.Validate(); err == nil {
		t.Fatal("unknown answer accepted")
	}
	r = validResult()
	a = r.Answers["hook"]
	a.Probabilities = map[string]float64{"0": .4, "1": .4}
	r.Answers["hook"] = a
	if err := r.Validate(); err == nil {
		t.Fatal("invalid probabilities accepted")
	}
}

func TestAudioFeaturesUnionAndSpeechOverlap(t *testing.T) {
	f := AudioFeatures(10, 20, []Event{{Start: 11, End: 14, Kind: "laugh"}, {Start: 13, End: 15, Kind: "laughter"}, {Start: 17.8, End: 18.2, Kind: "applause"}, {Start: 20.8, End: 21.5, Kind: "reaction"}, {Start: 25.1, End: 27, Kind: "applause"}}, []Interval{{Start: 10, End: 12}, {Start: 11, End: 13}, {Start: 14, End: 18}})
	if f.LaughSeconds != 4 {
		t.Fatalf("laugh union=%v", f.LaughSeconds)
	}
	if f.LaughSpeechOverlapSeconds != 3 {
		t.Fatalf("speech overlap=%v", f.LaughSpeechOverlapSeconds)
	}
	if f.ReactionDelay == nil || math.Abs(*f.ReactionDelay-0) > 1e-9 {
		t.Fatalf("reaction delay=%v", *f.ReactionDelay)
	}
	if f.LaughSpeechRatio < .428 || f.LaughSpeechRatio > .429 {
		t.Fatalf("ratio=%v", f.LaughSpeechRatio)
	}
}

func TestRankingReducesComedyWeightForExplanations(t *testing.T) {
	r := validResult()
	r.Answers["primary_type"] = Answer{Choice: "explanation"}
	r.Answers["funny"] = Answer{Score: 1}
	withHumor, _ := Score(r, Features{})
	r.Answers["funny"] = Answer{Score: 0}
	withoutHumor, _ := Score(r, Features{})
	if withHumor-withoutHumor > .031 {
		t.Fatalf("explanation humor delta=%v", withHumor-withoutHumor)
	}
	r.Answers["primary_type"] = Answer{Choice: "joke"}
	comedyHigh, _ := Score(r, Features{})
	r.Answers["funny"] = Answer{Score: 1}
	comedyHigh, _ = Score(r, Features{})
	r.Answers["funny"] = Answer{Score: 0}
	comedyLow, _ := Score(r, Features{})
	if comedyHigh-comedyLow < .12 {
		t.Fatalf("joke humor signal too weak: delta=%v", comedyHigh-comedyLow)
	}
}

func validResult() Result {
	answers := map[string]Answer{}
	for _, q := range Questions() {
		answers[q.Key] = Answer{Type: q.Type, Score: .5, Confidence: .5}
	}
	answers["hook"] = Answer{Type: "score", Score: .5, Confidence: .5, Legend: map[string]string{"0": "Weak", "1": "Strong"}, Probabilities: map[string]float64{"0": .5, "1": .5}}
	answers["primary_type"] = Answer{Type: "choice", Choice: "story", Confidence: .5, Probabilities: map[string]float64{"story": 1}}
	return Result{Answers: answers}
}

func TestLocalParserAcceptsCompleteDirectAnswerMap(t *testing.T) {
	wireAnswers := map[string]any{}
	for _, q := range Questions() {
		switch q.Type {
		case "noul":
			wireAnswers[q.Key] = map[string]any{"type": "noul", "noul": 0.5, "confidence": 0.5}
		case "score":
			wireAnswers[q.Key] = map[string]any{"type": "score", "score": 0.5, "confidence": 0.5, "legend": map[string]string{"0": "Weak", "1": "Strong"}, "probabilities": map[string]float64{"0": 0.5, "1": 0.5}}
		case "choice":
			wireAnswers[q.Key] = map[string]any{"type": "choice", "choice": "story", "confidence": 0.5, "probabilities": map[string]float64{"story": 1}}
		}
	}
	raw, err := json.Marshal(wireAnswers)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseResult(raw)
	if err != nil {
		t.Fatalf("complete direct answer map rejected: %v", err)
	}
	if len(got.Answers) != len(Questions()) || got.Answers["primary_type"].Choice != "story" {
		t.Fatalf("parsed incomplete result: %+v", got)
	}
}
func TestLocalParserAcceptsOmittedTypeWhenValueIsPresent(t *testing.T) {
	full := func() map[string]any {
		wireAnswers := map[string]any{}
		for _, q := range Questions() {
			switch q.Type {
			case "noul":
				wireAnswers[q.Key] = map[string]any{"type": "noul", "noul": 0.5, "confidence": 0.5}
			case "score":
				wireAnswers[q.Key] = map[string]any{"type": "score", "score": 0.5, "confidence": 0.5, "legend": map[string]string{"0": "Weak", "1": "Strong"}, "probabilities": map[string]float64{"0": 0.5, "1": 0.5}}
			case "choice":
				wireAnswers[q.Key] = map[string]any{"type": "choice", "choice": "story", "confidence": 0.5, "probabilities": map[string]float64{"story": 1}}
			}
		}
		return wireAnswers
	}
	omitted := full()
	for _, q := range Questions() {
		answer := omitted[q.Key].(map[string]any)
		delete(answer, "type")
		if q.Key == "surprising" {
			answer["noul"] = 0.25
		}
	}
	raw, err := json.Marshal(omitted)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseResult(raw)
	if err != nil {
		t.Fatalf("omitted types rejected: %v", err)
	}
	if got.Answers["surprising"].Type != "noul" || got.Answers["surprising"].Score != 0.25 {
		t.Fatalf("surprising = %+v", got.Answers["surprising"])
	}
	if got.Answers["hook"].Type != "score" || got.Answers["primary_type"].Type != "choice" || got.Answers["primary_type"].Choice != "story" {
		t.Fatalf("filled types = %+v %+v", got.Answers["hook"], got.Answers["primary_type"])
	}
	wrong := full()
	wrong["surprising"] = map[string]any{"type": "score", "noul": 0.5, "confidence": 0.5}
	raw, err = json.Marshal(wrong)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = parseResult(raw); err == nil {
		t.Fatal("accepted an explicit wrong type on surprising")
	}
	missing := full()
	missing["surprising"] = map[string]any{"confidence": 0.5}
	raw, err = json.Marshal(missing)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = parseResult(raw); err == nil {
		t.Fatal("accepted surprising with neither type nor noul")
	}
	alias := full()
	alias["surprising"] = map[string]any{"score": 0.25, "confidence": 0.4}
	alias["prior_context"] = map[string]any{"false": 0.75, "confidence": 0.6}
	hook := alias["hook"].(map[string]any)
	delete(hook, "confidence")
	delete(hook, "legend")
	delete(hook, "probabilities")
	kind := alias["primary_type"].(map[string]any)
	delete(kind, "confidence")
	delete(kind, "probabilities")
	raw, err = json.Marshal(alias)
	if err != nil {
		t.Fatal(err)
	}
	got, err = parseResult(raw)
	if err != nil {
		t.Fatalf("score alias and omitted confidence rejected: %v", err)
	}
	if got.Answers["surprising"].Type != "noul" || got.Answers["surprising"].Score != 0.25 {
		t.Fatalf("surprising alias = %+v", got.Answers["surprising"])
	}
	if got.Answers["prior_context"].Type != "noul" || got.Answers["prior_context"].Score != 0.25 || got.Answers["prior_context"].Confidence != 0.6 {
		t.Fatalf("prior context probability = %+v", got.Answers["prior_context"])
	}
	if got.Answers["hook"].Confidence != 0.5 || len(got.Answers["hook"].Legend) != 2 || len(got.Answers["hook"].Probabilities) != 2 {
		t.Fatalf("hook defaults = %+v", got.Answers["hook"])
	}
	if got.Answers["primary_type"].Choice != "story" || got.Answers["primary_type"].Probabilities["story"] != 1 {
		t.Fatalf("choice defaults = %+v", got.Answers["primary_type"])
	}
	named := full()
	named["argumentative"] = map[string]any{"argumentative": true, "confidence": 0.6}
	named["quotable"] = map[string]any{"quotable": 0.2, "confidence": 0.3}
	named["hook"] = map[string]any{"hook": 0.5, "confidence": 0.5}
	named["primary_type"] = map[string]any{"primary_type": "story", "confidence": 0.5}
	raw, err = json.Marshal(named)
	if err != nil {
		t.Fatal(err)
	}
	got, err = parseResult(raw)
	if err != nil {
		t.Fatalf("question-key value rejected: %v", err)
	}
	if got.Answers["argumentative"].Type != "noul" || got.Answers["argumentative"].Score != 1 || got.Answers["argumentative"].Confidence != 0.6 {
		t.Fatalf("argumentative = %+v", got.Answers["argumentative"])
	}
	if got.Answers["quotable"].Score != 0.2 || got.Answers["hook"].Type != "score" || got.Answers["hook"].Score != 0.5 || got.Answers["primary_type"].Choice != "story" {
		t.Fatalf("named values = quotable %+v hook %+v type %+v", got.Answers["quotable"], got.Answers["hook"], got.Answers["primary_type"])
	}
}

func TestLocalParserRejectsIncompleteOrEmptyEnvelope(t *testing.T) {
	for _, raw := range []string{`{"answers":{}}`, `{"standalone":{"type":"noul","noul":0.5,"confidence":0.5}}`} {
		if _, err := parseResult([]byte(raw)); err == nil {
			t.Fatalf("accepted incomplete local response %s", raw)
		}
		provider := NewOllamaProvider("fixture", func(context.Context, string) (string, error) { return raw, nil })
		if _, err := provider.Evaluate(context.Background(), Candidate{Start: 0, End: 10, Transcript: "fixture"}); !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("invalid model response should be classified, got %v", err)
		}
	}
}

func TestOllamaRepairsAnInvalidResponseWithTheSameEvidence(t *testing.T) {
	candidate := Candidate{Start: 0, End: 10, Transcript: "the exact source evidence"}
	provider := NewOllamaProvider("fixture", func(context.Context, string) (string, error) {
		return `{"answers":{}}`, nil
	})
	provider.Repair = func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, candidate.Transcript) {
			t.Fatal("repair lost the transcript")
		}
		answers := make(map[string]any)
		for _, question := range Questions() {
			value := any(0.75)
			if question.Type == "choice" {
				value = "story"
			}
			answers[question.Key] = map[string]any{question.Type: value, "confidence": 0.8}
		}
		raw, err := json.Marshal(map[string]any{"answers": answers})
		return string(raw), err
	}
	result, err := provider.Evaluate(context.Background(), candidate)
	if err != nil || result.Answers["hook"].Score != 0.75 || result.Answers["primary_type"].Choice != "story" {
		t.Fatalf("repaired response = %+v, %v", result, err)
	}
}

func TestJudgedWindowIncludesMCPCuts(t *testing.T) {
	if !JudgedWindow("short", "generated") || !JudgedWindow("window", "user") || !JudgedWindow("window", "mcp") {
		t.Fatal("publication cuts were excluded")
	}
	if JudgedWindow("window", "generated") || JudgedWindow("archive", "mcp") {
		t.Fatal("archive context was included")
	}
}

func TestLocalPromptDefinesFullTypedContractAndSpeakerSemantics(t *testing.T) {
	prompt, err := requestPrompt(Candidate{Start: 0, End: 12, Transcript: "Speaker 1: I met Alex yesterday.", Speakers: []string{"Speaker 1"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"\"answers\"", "standalone (noul)", "argumentative (noul)", "hook (score)", "primary_type (choice)", "confidence", "probabilities", "person named in the words is not a speaker", "supplied speaker list is authoritative"} {
		if !strings.Contains(prompt, fragment) {
			t.Errorf("prompt is missing contract fragment %q", fragment)
		}
	}
}
