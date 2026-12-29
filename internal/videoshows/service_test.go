package videoshows

import (
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestValidateLinkBounds(t *testing.T) {
	u := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	base := LinkInput{VideoID: u(), ShowCreatorID: u(), TenantID: u(), Source: "manual"}
	for _, tc := range []struct {
		name   string
		change func(*LinkInput)
	}{
		{"source", func(in *LinkInput) { in.Source = "channel" }},
		{"low confidence", func(in *LinkInput) { v := float32(-.01); in.Confidence = &v }},
		{"high confidence", func(in *LinkInput) { v := float32(1.01); in.Confidence = &v }},
		{"nan confidence", func(in *LinkInput) { v := float32(math.NaN()); in.Confidence = &v }},
		{"infinite confidence", func(in *LinkInput) { v := float32(math.Inf(1)); in.Confidence = &v }},
		{"episode number", func(in *LinkInput) { v := int32(0); in.EpisodeNumber = &v }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.change(&in)
			if err := validate(in); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}
