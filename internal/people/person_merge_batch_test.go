package people

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeMergeBatchIDs(t *testing.T) {
	keeper := "00000000-0000-4000-8000-000000000001"
	first := "00000000-0000-4000-8000-000000000002"
	second := "00000000-0000-4000-8000-000000000003"
	ids, target, err := normalizeMergeBatchIDs([]string{second, first}, keeper)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0].String() != first || ids[1].String() != second {
		t.Fatalf("unexpected stable source order: %v", ids)
	}
	if target.String() != keeper {
		t.Fatalf("unexpected keeper %s", target)
	}
}

func TestNormalizeMergeBatchIDsRejectsInvalidSelections(t *testing.T) {
	keeper := "00000000-0000-4000-8000-000000000001"
	other := "00000000-0000-4000-8000-000000000002"
	tests := []struct {
		name    string
		sources []string
		want    error
	}{
		{name: "empty"},
		{name: "keeper selected as source", sources: []string{keeper}, want: ErrPersonMergeSelf},
		{name: "duplicate source", sources: []string{other, other}},
		{name: "invalid source", sources: []string{"not-a-uuid"}},
		{name: "invalid keeper", sources: []string{other}, want: errors.New("invalid keeper")},
		{name: "too many sources", sources: make([]string, MaxBatchMergePeople)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := normalizeMergeBatchIDs(tt.sources, func() string {
				if tt.name == "invalid keeper" {
					return "bad"
				}
				return keeper
			}())
			if err == nil {
				t.Fatal("expected validation error")
			}
			if tt.want == ErrPersonMergeSelf && !errors.Is(err, ErrPersonMergeSelf) {
				t.Fatalf("got %v, want self-merge error", err)
			}
		})
	}
}

func TestNormalizeMergeBatchIDsBound(t *testing.T) {
	keeper := "00000000-0000-4000-8000-000000000001"
	tooMany := make([]string, MaxBatchMergePeople)
	for i := range tooMany {
		tooMany[i] = "00000000-0000-4000-8000-000000000002"
	}
	_, _, err := normalizeMergeBatchIDs(tooMany, keeper)
	if err == nil || !strings.Contains(err.Error(), "between 2 and 100") {
		t.Fatalf("unexpected error: %v", err)
	}
}
