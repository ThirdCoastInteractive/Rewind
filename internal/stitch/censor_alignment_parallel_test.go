package stitch

import (
	"context"
	"errors"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

type cueAlignFunc func(context.Context, alignment.Request) (alignment.Result, error)

func (f cueAlignFunc) Align(ctx context.Context, r alignment.Request) (alignment.Result, error) {
	return f(ctx, r)
}

func TestCensorAlignmentBoundsOverlapAndCommitsOnlyCompleteEvidence(t *testing.T) {
	for _, fail := range []bool{false, true} {
		raw := []byte(`[{"start":10,"end":14,"text":"we said fuck today"},{"start":20,"end":24,"text":"we said fuck today"},{"start":30,"end":34,"text":"we said fuck today"}]`)
		cues, _ := censor.LoadRich(raw)
		tr := &alignmentTranscript{path: "source", lang: "en", baseRaw: raw, cues: cues, align: map[int]struct{}{0: {}, 1: {}, 2: {}}}
		started, release := make(chan struct{}, 3), make(chan struct{})
		aligner := cueAlignFunc(func(ctx context.Context, r alignment.Request) (alignment.Result, error) {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return alignment.Result{}, ctx.Err()
			}
			if fail {
				return alignment.Result{}, errors.New("invalid evidence")
			}
			words := []alignment.Word{}
			for i, text := range []string{"we", "said", "fuck", "today"} {
				words = append(words, alignment.Word{Text: text, StartUS: r.StartUS + int64(i)*1_000_000, EndUS: r.StartUS + int64(i)*1_000_000 + 500_000})
			}
			return alignment.Result{Words: words}, nil
		})
		done := make(chan error, 1)
		go func() { done <- alignTranscriptCues(context.Background(), aligner, tr, censor.Options{Enabled: true}) }()
		<-started
		<-started
		select {
		case <-started:
			t.Fatal("more than two concurrent cue requests")
		default:
		}
		close(release)
		err := <-done
		if fail {
			if err == nil || len(tr.aligned) != 0 {
				t.Fatalf("partial evidence committed: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		aligned, err := censor.LoadRich(tr.aligned)
		if err != nil {
			t.Fatal(err)
		}
		for i, cue := range aligned {
			if len(cue.Words) != 4 || cue.Words[2].Start == nil || *cue.Words[2].Start != float64(12+i*10) {
				t.Fatalf("cue order/timing changed: %+v", cue)
			}
		}
	}
}
