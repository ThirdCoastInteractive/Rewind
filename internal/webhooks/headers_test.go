package webhooks

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/encryption"
)

func testEnc(t *testing.T) *encryption.Manager {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	enc, err := encryption.NewManagerWithChaCha20Poly1305(key)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func TestSealHeadersRoundTripHidesValue(t *testing.T) {
	const secret = "not-a-real-header-value"
	cipher, names, err := SealHeaders(testEnc(t), map[string]string{"authorization": "Bearer " + secret})
	if err != nil {
		t.Fatal(err)
	}
	if cipher == "" || strings.Contains(cipher, secret) || strings.Contains(cipher, "Bearer") {
		t.Fatal("ciphertext must not contain the header value")
	}
	if len(names) != 1 || names[0] != "Authorization" {
		t.Fatalf("names %v", names)
	}
	opened, err := OpenHeaders(testEnc(t), cipher)
	if err != nil {
		t.Fatal(err)
	}
	if opened["Authorization"] != "Bearer "+secret {
		t.Fatal("opened header did not match")
	}
	if got := MaskHeaderNames(names); got != "Authorization: ••••" {
		t.Fatal(got)
	}
	empty, emptyNames, err := SealHeaders(testEnc(t), nil)
	if err != nil || empty != "" || len(emptyNames) != 0 {
		t.Fatalf("empty seal %q %v %v", empty, emptyNames, err)
	}
}

func TestNormalizeHeadersRejectsReserved(t *testing.T) {
	for _, name := range []string{"Host", "Content-Type", "X-Rewind-Signature", "X-Rewind-Event"} {
		if _, _, err := NormalizeHeaders(map[string]string{name: "x"}); err == nil {
			t.Fatalf("expected %s to be rejected", name)
		}
	}
	if _, _, err := NormalizeHeaders(map[string]string{"Authorization": "ok\nline"}); err == nil {
		t.Fatal("expected a line break to be rejected")
	}
}

func TestPostSendsAuthorizationAndSignature(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	body := []byte(`{"ok":true}`)
	now := time.Unix(1_700_000_000, 0)
	code, _, err := Post(context.Background(), srv.Client(), Target{
		URL:        srv.URL,
		Secret:     "signing-secret",
		EventType:  EventTest,
		DeliveryID: "del-1",
		Headers: map[string]string{
			"Authorization":      "Bearer test-token",
			"X-Rewind-Signature": "forged",
		},
	}, body, now)
	if err != nil {
		t.Fatal(err)
	}
	if code != http.StatusNoContent {
		t.Fatal(code)
	}
	if got.Get("Authorization") != "Bearer test-token" {
		t.Fatal("authorization header missing")
	}
	want := Sign("signing-secret", now.Unix(), body)
	if got.Get("X-Rewind-Signature") != want {
		t.Fatal("signature was replaced or missing")
	}
	if got.Get("Content-Type") != "application/json" {
		t.Fatal(got.Get("Content-Type"))
	}
	if got.Get("X-Rewind-Event") != EventTest || got.Get("X-Rewind-Delivery") != "del-1" {
		t.Fatal("rewind headers missing")
	}
}
