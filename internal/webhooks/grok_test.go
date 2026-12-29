package webhooks

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestGrokAuthorizationAcceptsTheRoutineKey(t *testing.T) {
	got, err := GrokAuthorization("crsr_example")
	if err != nil || got != "Bearer crsr_example" {
		t.Fatalf("raw: %q %v", got, err)
	}
	got, err = GrokAuthorization("Bearer crsr_example")
	if err != nil || got != "Bearer crsr_example" {
		t.Fatalf("bearer: %q %v", got, err)
	}
	got, err = GrokAuthorization("Authorization: Bearer crsr_example")
	if err != nil || got != "Bearer crsr_example" {
		t.Fatalf("header: %q %v", got, err)
	}
	if _, err = GrokAuthorization("  "); err == nil {
		t.Fatal("blank key")
	}
	if _, err = GrokAuthorization("has space"); err == nil {
		t.Fatal("space in key")
	}
}

func TestBindReceiverRequiresAKeyWhenCreatingAGrokBot(t *testing.T) {
	mode, headers, set, err := BindReceiver(DeliveryGrokBot, "secret", nil, false, true, nil)
	if err != nil || mode != DeliveryGrokBot || !set || headers["Authorization"] != "Bearer secret" {
		t.Fatalf("create: %s %#v %v %v", mode, headers, set, err)
	}
	if _, _, _, err = BindReceiver(DeliveryGrokBot, "", nil, false, true, nil); err == nil {
		t.Fatal("create without key")
	}
	mode, headers, set, err = BindReceiver(DeliveryGrokBot, "", map[string]string{"Authorization": "Bearer kept"}, false, false, []string{"Authorization"})
	if err != nil || mode != DeliveryGrokBot || set || headers["Authorization"] != "Bearer kept" {
		t.Fatalf("keep: %s %#v %v %v", mode, headers, set, err)
	}
	mode, _, set, err = BindReceiver("", "", map[string]string{"X-Test": "1"}, true, true, nil)
	if err != nil || mode != DeliveryRewind || !set {
		t.Fatalf("rewind: %s %v %v", mode, set, err)
	}
}

func TestGrokEnvelopeCarriesContextAndTheEvent(t *testing.T) {
	when := time.Date(2026, 12, 2, 15, 4, 5, 0, time.UTC)
	body, err := GrokEnvelope("evt-1", "export.completed", when, []byte(`{"export_id":"e1"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	context, _ := got["context"].(string)
	if !strings.Contains(context, "export.completed") || !strings.Contains(context, "evt-1") {
		t.Fatalf("context %q", context)
	}
	if got["type"] != "export.completed" || got["id"] != "evt-1" {
		t.Fatalf("event %#v", got)
	}
	data, _ := got["data"].(map[string]any)
	if data["export_id"] != "e1" {
		t.Fatalf("data %#v", got["data"])
	}
	plain, err := EventBody(DeliveryRewind, "evt-1", "export.completed", when, []byte(`{"export_id":"e1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "context") {
		t.Fatalf("rewind body included context: %s", plain)
	}
	noted, err := GrokEnvelope("evt-2", EventStitchReviewSentBack, when, []byte(`{"summary":"Sent back: Cold open. fix the open"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(noted, &got); err != nil {
		t.Fatal(err)
	}
	context, _ = got["context"].(string)
	if !strings.HasPrefix(context, "Sent back: Cold open. fix the open\n") || !strings.Contains(context, EventStitchReviewSentBack) {
		t.Fatalf("review context %q", context)
	}
}

func TestGrokTerminalSkipsRetries(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404, 409, 422, 429} {
		if !GrokTerminal(code) || GrokTerminalMessage(code) == "" {
			t.Fatalf("code %d", code)
		}
	}
	if GrokTerminal(200) || GrokTerminal(500) || GrokTerminal(0) {
		t.Fatal("retryable codes were terminal")
	}
	if !strings.Contains(GrokTerminalMessage(429), "hourly limit") {
		t.Fatal(GrokTerminalMessage(429))
	}
	if !strings.Contains(GrokTerminalMessage(401), "key") {
		t.Fatal(GrokTerminalMessage(401))
	}
}
