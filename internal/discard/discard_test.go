package discard

import (
	"github.com/google/uuid"
	"strings"
	"testing"
)

func TestValidateItemRequiresReasonAndValidRange(t *testing.T) {
	item := Item{Type: "clip", SourceVideoID: uuid.New(), StartUS: 1, EndUS: 2, OwnerID: "owner", AuthorID: "human", AuthorName: "A Person", AuthorKind: Human}
	if err := validateItem(item); err == nil || !strings.Contains(err.Error(), "reason") {
		t.Fatalf("missing reason error = %v", err)
	}
	item.Reason = "because"
	if err := validateItem(item); err != nil {
		t.Fatalf("valid item: %v", err)
	}
	item.EndUS = 1
	if err := validateItem(item); err == nil {
		t.Fatal("empty interval accepted")
	}
	item.EndUS = 2
	item.StartUS = -1
	if err := validateItem(item); err == nil || !strings.Contains(err.Error(), "non-negative") {
		t.Fatalf("negative start error = %v", err)
	}
	item.StartUS = 1
	item.SourceVideoID = uuid.Nil
	if err := validateItem(item); err == nil || !strings.Contains(err.Error(), "source video id") {
		t.Fatalf("nil source error = %v", err)
	}
	layout := item
	layout.SourceVideoID = uuid.New()
	layout.Type = "layout"
	layout.StartUS, layout.EndUS = 0, 0
	if err := validateItem(layout); err == nil || !strings.Contains(err.Error(), "layout identity") {
		t.Fatalf("missing layout identity error = %v", err)
	}
	layout.LayoutIdentity = strings.Repeat("a", 64)
	if err := validateItem(layout); err != nil {
		t.Fatalf("valid layout identity: %v", err)
	}
	layout.LayoutIdentity = strings.Repeat("z", 64)
	if err := validateItem(layout); err == nil || !strings.Contains(err.Error(), "lowercase SHA-256") {
		t.Fatalf("invalid layout digest error = %v", err)
	}
}

func TestCanonicalLayoutIdentity(t *testing.T) {
	a := CanonicalLayoutIdentity([]byte(`{"layout":"stack"}`))
	b := CanonicalLayoutIdentity([]byte(`{"layout":"stack"}`))
	c := CanonicalLayoutIdentity([]byte(`{"layout":"side"}`))
	if a == "" || a != b || a == c {
		t.Fatalf("identities: %q %q %q", a, b, c)
	}
}

func TestBotCannotRestore(t *testing.T) {
	var service Service
	err := service.Restore(t.Context(), nil, uuid.New(), "owner", Author{ID: "agent", Kind: Bot})
	if err == nil || !strings.Contains(err.Error(), "only a human") {
		t.Fatalf("restore error=%v", err)
	}
}
