package alignment

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRecoverWordValidatesBothMeasurements(t *testing.T) {
	for _, tc := range []struct {
		name, second string
		accepted     bool
	}{
		{"matched", `{"text":"WORD!","start":12.04,"end":12.41,"score":0.78}`, true},
		{"bad confidence", `{"text":"word","start":12.04,"end":12.41,"score":0.03}`, false},
		{"different occurrence", `{"text":"word","start":12.7,"end":13,"score":0.97}`, false},
		{"excess tail", `{"text":"word","start":12,"end":12.51,"score":0.82}`, false},
		{"missing time", `{"text":"word","start":12.04,"score":0.86}`, false},
		{"different word", `{"text":"words","start":12.04,"end":12.41,"score":0.97}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/recover-word" || r.Method != http.MethodPost {
					t.Error("wrong endpoint")
				}
				io.WriteString(w, `{"measurements":[{"text":"Word","start":12,"end":12.33,"score":0.91},`+tc.second+`]}`)
			}))
			defer srv.Close()
			got, ok, err := (Client{URL: srv.URL}).RecoverWord(context.Background(), "source", "word", "my", "here", 12)
			if err != nil || ok != tc.accepted || got.SourceMeasured != tc.accepted {
				t.Fatalf("word %+v ok %v error %v", got, ok, err)
			}
			if ok && (got.StartUS != 12000000 || got.EndUS != 12410000 || *got.Score != .78) {
				t.Fatalf("did not preserve union %+v", got)
			}
		})
	}
}

func TestRecoveryKeepsOnlySharedSpeechContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"measurements":[
 {"text":"word","start":12,"end":12.33,"score":0.91,"context":["not","my","here","word"]},
 {"text":"word","start":12.04,"end":12.41,"score":0.78,"context":["just","my","here","word"]}
 ]}`)
	}))
	defer srv.Close()
	got, ok, err := (Client{URL: srv.URL}).RecoverWord(context.Background(), "source", "word", "my", "here", 12)
	if err != nil || !ok || got.SpeechContext == nil || *got.SpeechContext != [4]string{"", "my", "here", ""} {
		t.Fatalf("wrong speech anchors: %+v %v", got, err)
	}
}

func TestRepeatEdgeRequiresSecondAnchorOnBothReads(t *testing.T) {
	for _, tc := range []struct {
		prior string
		want  bool
	}{{"some", true}, {"other", false}, {"word", false}, {"", false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"measurements":[
 {"text":"word","start":12,"end":12.33,"score":0.91,"context":["some","word","",""]},
 {"text":"word","start":12.04,"end":12.41,"score":0.78,"context":["`+tc.prior+`","word","",""]}
 ]}`)
		}))
		client := Client{URL: srv.URL}
		_, ok, err := client.RecoverWithContext(context.Background(), "source", "word", "word", "", 12, SpeechOptions{PairedWord: true, Repeat: true})
		srv.Close()
		if err != nil || ok != tc.want {
			t.Fatalf("prior %q, ok %t, error %v", tc.prior, ok, err)
		}
	}
}
