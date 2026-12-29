package speakeridentity

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestExplicitOptOutAndInvalidEligibilitySkipProfileQueries(t *testing.T) {
	turns := []analysistimeline.Turn{{Start: 0, End: 40, Speaker: "a"}}
	in := SaveInput{Speaker: "a", PersonID: pgtype.UUID{Valid: true}, VoiceEligibility: "skip"}
	if err := autoEnrollVoice(context.Background(), nil, in, turns); err != nil {
		t.Fatal(err)
	}
	in.VoiceEligibility = "unknown"
	if err := autoEnrollVoice(context.Background(), nil, in, turns); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid eligibility returned %v", err)
	}
}

func TestEnrollmentSpeechExcludesOverlapAndDuplicateTime(t *testing.T) {
	for _, tc := range []struct {
		name  string
		turns []analysistimeline.Turn
		want  bool
	}{
		{"continuous", []analysistimeline.Turn{{Start: 0, End: 40, Speaker: "a"}}, true},
		{"short", []analysistimeline.Turn{{Start: 0, End: 29, Speaker: "a"}}, false},
		{"duplicate", []analysistimeline.Turn{{Start: 0, End: 20, Speaker: "a"}, {Start: 0, End: 20, Speaker: "a"}}, false},
		{"crosstalk", []analysistimeline.Turn{{Start: 0, End: 40, Speaker: "a"}, {Start: 10, End: 30, Speaker: "b"}}, false},
		{"separate", []analysistimeline.Turn{{Start: 0, End: 15, Speaker: "a"}, {Start: 20, End: 35, Speaker: "a"}}, true},
		{"nonfinite", []analysistimeline.Turn{{Start: 0, End: math.Inf(1), Speaker: "a"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasEnrollmentSpeech(tc.turns, "a"); got != tc.want {
				t.Fatalf("eligible=%v want %v", got, tc.want)
			}
		})
	}
}
