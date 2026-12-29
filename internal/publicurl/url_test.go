package publicurl

import (
	"testing"
)

func TestAbsoluteUsesOnlyConfiguredOrigin(t *testing.T) {
	t.Setenv("BASE_URL", "https://rewind.example")
	if got, err := Absolute("/admin/webhooks/youtube/callback"); err != nil || got != "https://rewind.example/admin/webhooks/youtube/callback" {
		t.Fatalf("%q %v", got, err)
	}
	for _, base := range []string{"javascript:bad", "//attacker.example", "https://user:secret@example.com", "https://example.com/?secret=1"} {
		t.Setenv("BASE_URL", base)
		if _, err := Absolute("/path"); err == nil {
			t.Fatalf("accepted invalid origin %s", base)
		}
	}
	t.Setenv("BASE_URL", "https://rewind.example")
	for _, target := range []string{"https://attacker.example/", "//attacker.example/"} {
		if _, err := Absolute(target); err == nil {
			t.Fatal("accepted external target")
		}
	}
}
