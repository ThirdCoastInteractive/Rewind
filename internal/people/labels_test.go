package people

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAliasNamesByIDSkipsEmpty(t *testing.T) {
	got, err := NamesByID(context.Background(), nil, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
	got, err = NamesByID(context.Background(), nil, []string{"", "  "})
	if err != nil || len(got) != 0 {
		t.Fatalf("blank %v %v", got, err)
	}
	if _, err = NamesByID(context.Background(), nil, []string{"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}); !errors.Is(err, ErrDatabaseUnavailable) {
		t.Fatal(err)
	}
}

func TestAliasNamesByIDQuery(t *testing.T) {
	sql := strings.ToLower(namesByIDSQL)
	for _, needle := range []string{"person_aliases", "offensive", "any($1::uuid[])", "p.name"} {
		if !strings.Contains(sql, needle) {
			t.Fatalf("missing %q", needle)
		}
	}
}
