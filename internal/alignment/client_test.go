package alignment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOnlyPlaybackAndExportsRequestPriority(t *testing.T) {
	for _, lane := range []string{"", "playback"} {
		t.Run("lane="+lane, func(t *testing.T) {
			ctx := context.Background()
			if lane != "" {
				ctx = WithPlaybackPriority(ctx)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("X-Rewind-Alignment-Priority"); got != lane {
					t.Errorf("%s priority %q, want %q", r.URL.Path, got, lane)
				}
				w.Header().Set("X-Rewind-Alignment-Wait-Ms", "11")
				w.Header().Set("X-Rewind-Alignment-Audio", "pcm")
				fmt.Fprint(w, `{"state":"valid","words":[{"text":"window","start":3.2,"end":3.6,"score":0.9}],"measurements":[]}`)
			}))
			defer server.Close()
			c := Client{URL: server.URL, HTTP: server.Client()}
			req := Request{AudioPath: "x", Language: "en", Text: "window", StartUS: 3e6, EndUS: 4e6}
			if got, err := c.Measure(ctx, req, 120000); err != nil || len(got) != 1 {
				t.Fatalf("measurement %v, %v", got, err)
			}
			if _, ok, err := c.RecoverWord(ctx, "x", "window", "", "", 3.2); err != nil || ok {
				t.Fatalf("empty recovery accepted=%v, err=%v", ok, err)
			}
		})
	}
}

func TestInferenceRestartsOnceWithSameBody(t *testing.T) {
	for _, code := range []int{http.StatusOK, http.StatusServiceUnavailable, http.StatusBadRequest} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var calls, probes int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" {
					probes++
					fmt.Fprint(w, `{"state":"ready"}`)
					return
				}
				calls++
				var payload requestJSON
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Text != "window" || payload.Start != 3 {
					t.Errorf("unexpected payload: %+v, %v", payload, err)
				}
				if calls == 1 && code != http.StatusBadRequest {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.WriteHeader(code)
				fmt.Fprint(w, `{"state":"unalignable"}`)
			}))
			defer server.Close()
			client := Client{URL: server.URL, HTTP: server.Client()}
			got, err := client.alignRequest(context.Background(), Request{StartUS: 3e6, EndUS: 4e6}, 0, "window")
			want := 2
			if code == http.StatusBadRequest {
				want = 1
			}
			if calls != want || probes != want-1 || (err == nil) != (code == http.StatusOK) || (err == nil && got.State != "unalignable") {
				t.Fatalf("calls=%d probes=%d result=%+v err=%v", calls, probes, got, err)
			}
		})
	}
}

func TestAlignUsesContextAndPreservesKnownTiming(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req requestJSON
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Start != 10 || req.End != 12 || req.Pad != 1.25 {
			t.Fatalf("unexpected request window: %+v", req)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"valid","words":[{"text":"shit","start":9.95,"end":10.08,"score":0.91},{"text":"you","start":10.10,"end":10.24,"score":0.95},{"text":"get","start":10.28,"end":10.44,"score":0.92}]}`))
	}))
	defer server.Close()

	knownScore := 0.73
	client := Client{URL: server.URL, HTTP: server.Client()}
	got, err := client.Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4", Text: "shit you get", Language: "en",
		StartUS: 10_000_000, EndUS: 12_000_000,
		Known: []Word{{Text: "you", StartUS: 10_120_000, EndUS: 10_260_000, Score: &knownScore}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Words) != 3 {
		t.Fatalf("got %d words", len(got.Words))
	}
	if got.Words[0].Text != "shit" || got.Words[0].StartUS != 9_950_000 {
		t.Fatalf("missing word did not use source alignment: %+v", got.Words[0])
	}
	if got.Words[1].StartUS != 10_120_000 || got.Words[1].EndUS != 10_260_000 || got.Words[1].Score == nil || *got.Words[1].Score != knownScore {
		t.Fatalf("existing timing/score was not preserved: %+v", got.Words[1])
	}
}

func TestAlignRejectsWordsPlacedBeforeTheCue(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req requestJSON
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Pad != 1.25 {
			t.Fatalf("pad = %v", req.Pad)
		}
		// The model heard the previous sentence in the pad and timed the whole
		// cue there, about a second before the spoken words.
		_, _ = w.Write([]byte(`{"state":"valid","words":[{"text":"-","start":4899.163,"end":4899.203,"score":0.999},{"text":"Fuckin'","start":4899.223,"end":4899.624,"score":0.48},{"text":"is","start":4899.685,"end":4899.765,"score":0.587},{"text":"loosey","start":4899.805,"end":4900.388,"score":0.655},{"text":"goosey","start":4900.408,"end":4900.649,"score":0.315}]}`))
	}))
	defer server.Close()
	_, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4",
		Text:      "- Fuckin' is loosey goosey.",
		Language:  "en",
		StartUS:   4_900_292_000,
		EndUS:     4_902_572_000,
	})
	var window *CueWindowError
	if err == nil || !errors.As(err, &window) || window.Index != 0 || !strings.Contains(err.Error(), "outside the cue") {
		t.Fatal(err)
	}
}

func TestAlignReportsLaterTokensWhenTheFirstIsOutside(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"state":"valid","words":[{"text":"Throwing","start":9.25,"end":9.5},{"text":"goddamn","start":10.25,"end":10.5}]}`))
	}))
	defer server.Close()
	_, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4",
		Text:      "Throwing goddamn",
		Language:  "en",
		StartUS:   10_000_000,
		EndUS:     12_000_000,
	})
	var window *CueWindowError
	if !errors.As(err, &window) {
		t.Fatal(err)
	}
	if window.Index != 0 || len(window.Words) != 2 || len(window.Outside) != 2 || !window.Outside[0] || window.Outside[1] {
		t.Fatalf("%+v", window)
	}
	if window.Words[1].StartUS != 10_250_000 || window.Words[1].EndUS != 10_500_000 {
		t.Fatalf("in-window token %+v", window.Words[1])
	}
}

func TestAlignFailsClosedForPartialResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"state":"partial_unalignable","words":[{"text":"hello","start":1.0,"end":1.2}]}`))
	}))
	defer server.Close()
	_, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4", Text: "hello world", Language: "en", StartUS: 1_000_000, EndUS: 2_000_000,
	})
	if err == nil {
		t.Fatal("partial alignment was accepted")
	}
}

func TestAlignRetriesPartialWithWiderContext(t *testing.T) {
	var pads []float64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req requestJSON
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		pads = append(pads, req.Pad)
		if len(pads) == 1 {
			_, _ = w.Write([]byte(`{"state":"partial_unalignable","error":"boundary token clipped"}`))
			return
		}
		_, _ = w.Write([]byte(`{"state":"valid","words":[{"text":"Fucking","start":21.05,"end":21.25},{"text":"support","start":21.31,"end":21.55}]}`))
	}))
	defer server.Close()

	got, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4", Text: "Fucking support", Language: "en", StartUS: 21_000_000, EndUS: 22_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Words) != 2 || len(pads) != 2 || pads[0] != 1.25 || pads[1] != 2.5 {
		t.Fatalf("got words=%v pads=%v", got.Words, pads)
	}
}

func TestAlignDoesNotRetryWhenWiderWindowExceedsLimit(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"state":"partial_unalignable","error":"partial"}`))
	}))
	defer server.Close()
	_, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4", Text: "hello", Language: "en", StartUS: 0, EndUS: 117_000_000,
	})
	if err == nil || calls != 1 {
		t.Fatalf("err=%v calls=%d, wanted fail-closed without retry", err, calls)
	}
}

func TestAlignIgnoresPunctuationOnlyResponseTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"state":"valid","words":[{"text":"-","start":10.0,"end":10.01},{"text":"Fuck","start":10.1,"end":10.3},{"text":"you.","start":10.31,"end":10.5}]}`))
	}))
	defer server.Close()
	got, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4", Text: "Fuck you.", Language: "en", StartUS: 10_000_000, EndUS: 11_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Words) != 2 || got.Words[0].Text != "Fuck" || got.Words[1].Text != "you." {
		t.Fatalf("unexpected lexical tokens: %+v", got.Words)
	}
}

func TestAlignChunksCueLongerThanTheServiceWindow(t *testing.T) {
	var windows []requestJSON
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req requestJSON
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		windows = append(windows, req)
		_, _ = w.Write([]byte(wordsInsideWindow(req.Text, req.Start, req.End)))
	}))
	defer server.Close()
	got, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4", Text: "one two three four", Language: "en",
		StartUS: 0, EndUS: 200_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) < 2 || len(got.Words) != 4 {
		t.Fatalf("windows=%d words=%d", len(windows), len(got.Words))
	}
	for i, win := range windows {
		if win.End-win.Start > 110.01 || win.Pad != 1.25 {
			t.Fatalf("window %d exceeds the service limit: %+v", i, win)
		}
	}
	if windows[0].Start != 0 || windows[len(windows)-1].End != 200 {
		t.Fatalf("chunks did not cover the cue: %+v", windows)
	}
	for i, word := range got.Words {
		if word.Text != []string{"one", "two", "three", "four"}[i] {
			t.Fatalf("word %d = %+v", i, word)
		}
		if i > 0 && word.StartUS < got.Words[i-1].EndUS {
			t.Fatalf("overlapped at %d: %+v", i, got.Words)
		}
	}
}

func TestAlignKeepsACommaNumberWholeWhenTheCueIsSplit(t *testing.T) {
	var texts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req requestJSON
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, req.Text)
		_, _ = w.Write([]byte(wordsInsideWindow(req.Text, req.Start, req.End)))
	}))
	defer server.Close()
	got, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video.mp4", Text: "one 10,000 three four", Language: "en",
		StartUS: 0, EndUS: 200_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(texts, " ")
	if strings.Contains(joined, "zero") || !strings.Contains(joined, "ten thousand") {
		t.Fatalf("number was split before it was spoken: %q", joined)
	}
	if len(got.Words) != 5 || got.Words[1].Text != "10" || got.Words[2].Text != "000" {
		t.Fatalf("words %+v", got.Words)
	}
}

func TestAlignRejectsOneTokenLongerThanTheServiceWindow(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		_, _ = w.Write([]byte(`{"state":"valid","words":[]}`))
	}))
	defer server.Close()
	_, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4", Text: "hello", Language: "en", StartUS: 0, EndUS: 200_000_000,
	})
	if err == nil || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}

func TestAlignRejectsOverlappingChunkTimings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req requestJSON
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		tokens := strings.Fields(req.Text)
		if len(tokens) == 0 {
			t.Fatal("empty chunk")
		}
		// The last word of an earlier chunk ends 400ms past the boundary,
		// still inside the cue slack, and overlaps the next chunk's first word.
		body := fmt.Sprintf(`{"state":"valid","words":[{"text":%q,"start":%g,"end":%g}]}`, tokens[0], req.End-0.2, req.End+0.4)
		if len(tokens) > 1 {
			parts := make([]string, len(tokens))
			for i, tok := range tokens {
				start, end := req.Start+0.2*float64(i+1), req.Start+0.2*float64(i+1)+0.1
				if i == len(tokens)-1 {
					start, end = req.End-0.2, req.End+0.4
				}
				parts[i] = fmt.Sprintf(`{"text":%q,"start":%g,"end":%g}`, tok, start, end)
			}
			body = `{"state":"valid","words":[` + strings.Join(parts, ",") + `]}`
		}
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	_, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video/source.mp4", Text: "one two three four", Language: "en",
		StartUS: 0, EndUS: 200_000_000,
	})
	if err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatal(err)
	}
}

func wordsInsideWindow(text string, start, end float64) string {
	tokens := strings.Fields(text)
	parts := make([]string, len(tokens))
	span := end - start
	for i, tok := range tokens {
		wordStart := start + span*float64(i+1)/float64(len(tokens)+1)
		wordEnd := wordStart + span/float64(len(tokens)+1)/2
		parts[i] = fmt.Sprintf(`{"text":%q,"start":%.6f,"end":%.6f}`, tok, wordStart, wordEnd)
	}
	return `{"state":"valid","words":[` + strings.Join(parts, ",") + `]}`
}

func TestWaitReadyRequiresReadyHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/health" {
			t.Fatalf("unexpected health request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"ready"}`))
	}))
	defer server.Close()

	if err := (Client{URL: server.URL, HTTP: server.Client()}).WaitReady(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWaitReadyHonorsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (Client{URL: "http://127.0.0.1:1"}).WaitReady(ctx); err == nil {
		t.Fatal("WaitReady succeeded with a cancelled context")
	}
}

func TestAlignSendsLexicalTokensForHyphenatedWords(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req requestJSON
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Text != "B Dubs isn't Domino's" {
			t.Fatalf("alignment input tokens: %q", req.Text)
		}
		_, _ = w.Write([]byte(`{"state":"valid","words":[{"text":"B","start":10.1,"end":10.2},{"text":"Dubs","start":10.21,"end":10.4},{"text":"isn't","start":10.41,"end":10.6},{"text":"Domino's","start":10.61,"end":10.9}]}`))
	}))
	defer server.Close()
	got, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{AudioPath: "/downloads/video.mp4", Text: "B-Dubs isn't Domino's.", Language: "en", StartUS: 10_000_000, EndUS: 11_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Words) != 4 || got.Words[0].EndUS != 10_200_000 || got.Words[1].StartUS != 10_210_000 {
		t.Fatalf("service timings changed: %+v", got.Words)
	}
}

func TestAlignSpellsDigitsAndRestoresTheOriginalToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req requestJSON
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Text != "five hundred million on the fucking game" {
			t.Fatalf("alignment input tokens: %q", req.Text)
		}
		_, _ = w.Write([]byte(`{"state":"valid","words":[{"text":"five","start":10.0,"end":10.5,"score":0.78},{"text":"hundred","start":10.5,"end":11.0,"score":0.77},{"text":"million","start":11.0,"end":11.5},{"text":"on","start":11.5,"end":12.0},{"text":"the","start":12.0,"end":12.25},{"text":"fucking","start":12.25,"end":12.5,"score":0.89},{"text":"game","start":12.5,"end":13.0}]}`))
	}))
	defer server.Close()
	got, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video.mp4", Text: "500 million on the fucking game", Language: "en",
		StartUS: 10_000_000, EndUS: 13_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Words) != 6 || got.Words[0].Text != "500" || got.Words[0].StartUS != 10_000_000 || got.Words[0].EndUS != 11_000_000 {
		t.Fatalf("number token: %+v", got.Words)
	}
	if got.Words[4].Text != "fucking" || got.Words[4].StartUS != 12_250_000 {
		t.Fatalf("swear token: %+v", got.Words[4])
	}
}

func TestAlignNormalizesLanguageCurlyApostrophesAndStandaloneQuotes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req requestJSON
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Language != "en" {
			t.Fatalf("language = %q, want en", req.Language)
		}
		if req.Text != "don't say fuck" {
			t.Fatalf("text = %q, want don't say fuck", req.Text)
		}
		_, _ = w.Write([]byte(`{"state":"valid","words":[{"text":"don't","start":10.1,"end":10.3},{"text":"say","start":10.31,"end":10.5},{"text":"fuck","start":10.51,"end":10.8}]}`))
	}))
	defer server.Close()
	got, err := (Client{URL: server.URL, HTTP: server.Client()}).Align(context.Background(), Request{
		AudioPath: "/downloads/video.mp4",
		Text:      "don\u2019t say ' fuck '",
		Language:  "en-US",
		StartUS:   10_000_000,
		EndUS:     11_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Words) != 3 || got.Words[2].Text != "fuck" || got.Words[2].StartUS != 10_510_000 {
		t.Fatalf("words = %+v", got.Words)
	}
}

func TestAlignPartialKeepsTimedTokensWhenUnrelatedTokenIsNull(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"state":"partial_unalignable","words":[{"text":"xqc","start":null,"end":null},{"text":"said","start":10.2,"end":10.4},{"text":"fuck","start":10.45,"end":10.75}]}`))
	}))
	defer server.Close()
	client := Client{URL: server.URL, HTTP: server.Client()}
	if _, err := client.Align(context.Background(), Request{
		AudioPath: "/downloads/video.mp4", Text: "xqc said fuck", Language: "en",
		StartUS: 10_000_000, EndUS: 11_000_000,
	}); err == nil {
		t.Fatal("strict Align should still reject partial_unalignable")
	}
	got, err := client.AlignPartial(context.Background(), Request{
		AudioPath: "/downloads/video.mp4", Text: "xqc said fuck", Language: "en",
		StartUS: 10_000_000, EndUS: 11_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Words) != 3 || !got.Words[0].Untimed || got.Words[2].Untimed || got.Words[2].StartUS != 10_450_000 {
		t.Fatalf("partial words = %+v", got.Words)
	}
}
