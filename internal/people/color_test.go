package people

import (
	"context"
	"errors"
	"testing"
)

func TestValidPersonColor(t *testing.T) {
	if !ValidPersonColor("#a94242") || !ValidPersonColor("#42eb73") || !ValidPersonColor("#000000") || !ValidPersonColor("#ffffff") {
		t.Fatal("expected lowercase #rrggbb")
	}
	for _, bad := range []string{"", "#A94242", "#a9424", "#a942422", "a94242", "#a9424g", "#a94242 ", " #a94242", "#abc", "#aabbccdd"} {
		if ValidPersonColor(bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestAvailableSwatchesNilPool(t *testing.T) {
	_, err := AvailableSwatches(context.Background(), nil)
	if !errors.Is(err, ErrDatabaseUnavailable) {
		t.Fatal(err)
	}
}

func TestSavePersonColor(t *testing.T) {
	ctx := context.Background()
	if err := SavePersonColor(ctx, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := SavePersonColor(ctx, nil, "", "#A94242"); err == nil {
		t.Fatal("expected uppercase to be rejected")
	}
	if err := SavePersonColor(ctx, nil, "", "red"); err == nil {
		t.Fatal("expected invalid color")
	}
	err := SavePersonColor(ctx, nil, "00000000-0000-0000-0000-000000000001", "#a94242")
	if !errors.Is(err, ErrDatabaseUnavailable) {
		t.Fatal(err)
	}
}
