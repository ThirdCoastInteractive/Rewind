package webhooks

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestSignAndVerify(t *testing.T) {
	body := []byte(`{"id":"1","type":"video.ready_for_clipping","data":{}}`)
	now := time.Unix(1_700_000_000, 0)
	sig := Sign("secret", now.Unix(), body)
	if err := Verify("secret", strconv.FormatInt(now.Unix(), 10), sig, body, now); err != nil {
		t.Fatal(err)
	}
	if err := Verify("secret", strconv.FormatInt(now.Unix(), 10), "sha256="+sig, body, now); err != nil {
		t.Fatal(err)
	}
	if err := Verify("secret", strconv.FormatInt(now.Unix(), 10), sig, body, now.Add(6*time.Minute)); err == nil {
		t.Fatal("expected a stale timestamp to fail")
	}
	if err := Verify("other", strconv.FormatInt(now.Unix(), 10), sig, body, now); err == nil {
		t.Fatal("expected a bad signature to fail")
	}
}

func TestScheduleWindow(t *testing.T) {
	created := time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)
	next, dead := Schedule(created, 1, created)
	if dead || next.Sub(created) != 30*time.Second {
		t.Fatalf("first retry: next=%s dead=%v", next, dead)
	}
	next, dead = Schedule(created, 7, created)
	if dead || next.Sub(created) != 12*time.Hour {
		t.Fatalf("last retry: next=%s dead=%v", next, dead)
	}
	if _, dead = Schedule(created, 8, created); !dead {
		t.Fatal("attempt 8 should be dead")
	}
	if _, dead = Schedule(created, 2, created.Add(24*time.Hour)); !dead {
		t.Fatal("a retry past 24h should be dead")
	}
}

func TestFilterAndTypes(t *testing.T) {
	types, err := NormalizeTypes([]string{" video.created, video.ready_for_clipping "})
	if err != nil || len(types) != 2 {
		t.Fatalf("types %v %v", types, err)
	}
	if _, err = NormalizeTypes([]string{"*", "video.created"}); err == nil {
		t.Fatal("expected mixed * to fail")
	}
	if _, err = NormalizeTypes([]string{"nope"}); err == nil {
		t.Fatal("expected unknown type to fail")
	}
	for _, kind := range []string{
		EventStitchReviewSubmitted, EventStitchReviewSentBack, EventStitchReviewApproved,
		EventStitchReviewDropped, EventStitchReviewReturned, EventStitchReviewWithdrawn,
		EventStitchReviewReopened, EventStitchReviewRevised, EventStitchReviewUnlocked,
	} {
		got, err := NormalizeTypes([]string{kind})
		if err != nil || len(got) != 1 || got[0] != kind {
			t.Fatalf("%s: %v %v", kind, got, err)
		}
	}
	if !Wants([]string{"video.created"}, true, EventReady) {
		t.Fatal("auto_clip should receive ready")
	}
	if Wants([]string{"video.created"}, false, EventReady) {
		t.Fatal("ready was not subscribed")
	}
	filter, err := ParseFilter([]byte(`{"show":"Kino","folder":"folder-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !filter.Match(map[string]any{"creator_id": "Kino", "folder_id": "folder-1"}) {
		t.Fatal("expected show and folder to match")
	}
	if filter.Match(map[string]any{"creator_id": "other", "folder_id": "folder-1"}) {
		t.Fatal("show filter should reject a different creator")
	}
	if _, err = ParseFilter([]byte(`{"nope":"x"}`)); err == nil {
		t.Fatal("expected unknown filter key to fail")
	}
}

func TestValidateURL(t *testing.T) {
	if _, err := ValidateURL("http://example.com/hook"); err == nil {
		t.Fatal("http should be rejected")
	}
	if _, err := ValidateURL("https://user:pass@example.com/hook"); err == nil {
		t.Fatal("userinfo should be rejected")
	}
	got, err := ValidateURL(" https://example.com/hook ")
	if err != nil || got != "https://example.com/hook" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestPostSignsBody(t *testing.T) {
	var gotSig, gotEvent, gotDelivery, gotStamp string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-Rewind-Signature")
		gotEvent = r.Header.Get("X-Rewind-Event")
		gotDelivery = r.Header.Get("X-Rewind-Delivery")
		gotStamp = r.Header.Get("X-Rewind-Timestamp")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	now := time.Unix(1_700_000_100, 0)
	body := []byte(`{"id":"evt","type":"webhook.test","data":{}}`)
	code, _, err := Post(t.Context(), srv.Client(), Target{
		URL:        srv.URL,
		Secret:     "secret",
		EventType:  EventTest,
		DeliveryID: "del-1",
	}, body, now)
	if err != nil {
		t.Fatal(err)
	}
	if code != http.StatusNoContent || gotEvent != EventTest || gotDelivery != "del-1" {
		t.Fatalf("code %d event %s delivery %s", code, gotEvent, gotDelivery)
	}
	if !bytes.Equal(gotBody, body) {
		t.Fatalf("body %s", gotBody)
	}
	if err = Verify("secret", gotStamp, gotSig, body, now); err != nil {
		t.Fatal(err)
	}
}
