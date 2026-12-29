package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/pkg/archive"
)

func TestTextclsDoesNotRestartOnOneSlowHealthProbe(t *testing.T) {
	now := time.Now()
	state, _, _, _, _ := stepTextclsLoop(newTextclsLoop(), now, true, "", false, 0, false)
	state, gate, spawn, _, _ := stepTextclsLoop(state, now.Add(textclsHealthInterval), false, "context deadline exceeded", false, 0, false)
	if gate.Up || spawn || state.attempts != 0 {
		t.Fatalf("first timeout should report down without restarting: gate=%+v spawn=%v", gate, spawn)
	}
	_, _, spawn, _, _ = stepTextclsLoop(state, now.Add(2*textclsHealthInterval), false, "context deadline exceeded", false, 0, false)
	if !spawn {
		t.Fatal("second consecutive timeout should restart the child")
	}
}

func TestProbeConnectionRefusedIsDown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client := &http.Client{Timeout: time.Second}
	status, last := probeHTTP(ctx, client, "http://"+addr+"/health", "")
	if status != "down" {
		t.Fatalf("status=%s last=%s", status, last)
	}
	if !strings.Contains(strings.ToLower(last), "refused") {
		t.Fatalf("last=%q, want connection refused", last)
	}
}

func TestProbeSuccessIsUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	status, last := probeHTTP(context.Background(), srv.Client(), srv.URL+"/health", "")
	if status != "up" || last != "" {
		t.Fatalf("status=%s last=%q", status, last)
	}
}

func TestTextclsBackoffExhaustedParksJob(t *testing.T) {
	status, last, apply := textclsJobStatus(textclsGate{
		Known:          true,
		Attempts:       textclsMaxRestarts,
		MaxAttempts:    textclsMaxRestarts,
		Restarting:     false,
		DownFor:        time.Minute,
		HealthInterval: textclsHealthInterval,
		ProbeError:     "dial tcp 127.0.0.1:3004: connect: connection refused",
	})
	if !apply || status != "waiting_model" {
		t.Fatalf("status=%s apply=%v", status, apply)
	}
	if !strings.Contains(last, "runtime is down") || !strings.Contains(last, "connection refused") {
		t.Fatalf("last=%q", last)
	}
	err := textclsUnavailableAt(textclsGate{
		Known:       true,
		Attempts:    textclsMaxRestarts,
		MaxAttempts: textclsMaxRestarts,
		Restarting:  false,
		ProbeError:  "connection refused",
		DownFor:     time.Minute,
	})
	if !errors.Is(err, mlcore.ErrWaitingModel) {
		t.Fatalf("err=%v", err)
	}
	got, lastErr, retry := mlJobOutcome(err, 0)
	if got != "waiting_model" || retry != 120 || !strings.Contains(lastErr, "runtime is down") {
		t.Fatalf("outcome=(%s,%q,%d)", got, lastErr, retry)
	}
}

func TestTextclsRestartInFlightStaysWaiting(t *testing.T) {
	status, last, apply := textclsJobStatus(textclsGate{
		Known:          true,
		Attempts:       1,
		MaxAttempts:    textclsMaxRestarts,
		Restarting:     true,
		DownFor:        textclsHealthInterval,
		HealthInterval: textclsHealthInterval,
		ProbeError:     "connection refused",
	})
	if !apply || status != "waiting_model" {
		t.Fatalf("status=%s apply=%v", status, apply)
	}
	if !strings.Contains(last, "runtime is down") {
		t.Fatalf("silent waiting_model: %q", last)
	}
}

func TestServeRuntimeHealthListsRuntimes(t *testing.T) {
	publishRuntimeHealth(archive.RuntimeHealthViewFrom(nil, time.Now()))
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rr := httptest.NewRecorder()
	serveRuntimeHealth(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	var view archive.RuntimeHealthView
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, rt := range view.Runtimes {
		names[rt.Name] = true
		if rt.Status != "up" && rt.Status != "down" {
			t.Fatalf("%s status=%s", rt.Name, rt.Status)
		}
	}
	for _, name := range []string{"textcls", "sentiment", "toxicity"} {
		if !names[name] {
			t.Fatalf("missing %s in %s", name, rr.Body.String())
		}
	}
}

func TestTextclsHealthLoopStopsAtFailureCap(t *testing.T) {
	s := newTextclsLoop()
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	spawns := 0
	var gate textclsGate
	for i := 0; i < 40; i++ {
		var spawn bool
		s, gate, spawn, _, _ = stepTextclsLoop(s, now, false, "connection refused", false, int32(s.attempts), false)
		if spawn {
			spawns++
		}
		now = now.Add(textclsHealthInterval)
	}
	if spawns != textclsMaxRestarts {
		t.Fatalf("spawns=%d want %d", spawns, textclsMaxRestarts)
	}
	status, last, apply := textclsJobStatus(gate)
	if !apply || status != "waiting_model" || !strings.Contains(last, "runtime is down") {
		t.Fatalf("status=%s apply=%v last=%q", status, apply, last)
	}
}

func TestTextclsHealthLoopHonorsStoredFailureCap(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	_, gate, spawn, exhausted, clearCap := stepTextclsLoop(newTextclsLoop(), now, false, "connection refused", false, archive.RuntimeFailureCap, false)
	if spawn || clearCap || !exhausted {
		t.Fatalf("spawn=%v clear=%v exhausted=%v", spawn, clearCap, exhausted)
	}
	status, last, apply := textclsJobStatus(gate)
	if !apply || status != "waiting_model" || !strings.Contains(last, "runtime is down") {
		t.Fatalf("status=%s apply=%v last=%q", status, apply, last)
	}
}

func TestTextclsHealthLoopBriefUpDoesNotResetCap(t *testing.T) {
	s := newTextclsLoop()
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	var spawn, clearCap bool
	s, _, spawn, _, clearCap = stepTextclsLoop(s, now, false, "connection refused", false, 0, false)
	if !spawn || clearCap || s.attempts != 1 {
		t.Fatalf("attempts=%d spawn=%v clear=%v", s.attempts, spawn, clearCap)
	}
	now = now.Add(time.Second)
	var gate textclsGate
	s, gate, spawn, _, clearCap = stepTextclsLoop(s, now, true, "", false, int32(s.attempts), false)
	if spawn || clearCap || !gate.Up || s.attempts != 1 {
		t.Fatalf("brief up attempts=%d spawn=%v clear=%v up=%v", s.attempts, spawn, clearCap, gate.Up)
	}
	now = now.Add(textclsHealthInterval)
	s, _, spawn, _, _ = stepTextclsLoop(s, now, false, "connection refused", false, int32(s.attempts), false)
	if !spawn || s.attempts != 2 {
		t.Fatalf("attempts=%d spawn=%v", s.attempts, spawn)
	}
}

func TestTextclsHealthLoopSustainedUpResetsCap(t *testing.T) {
	s := textclsLoop{attempts: textclsMaxRestarts, backoff: 5 * time.Second, loggedExhausted: true}
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	var spawn, clearCap bool
	s, _, spawn, _, clearCap = stepTextclsLoop(s, now, true, "", false, archive.RuntimeFailureCap, false)
	if clearCap || spawn || s.attempts != textclsMaxRestarts {
		t.Fatalf("first up attempts=%d spawn=%v clear=%v", s.attempts, spawn, clearCap)
	}
	now = now.Add(textclsCapResetAfter)
	var gate textclsGate
	s, gate, spawn, _, clearCap = stepTextclsLoop(s, now, true, "", false, archive.RuntimeFailureCap, false)
	if !clearCap || !gate.Up || spawn || s.attempts != 0 {
		t.Fatalf("sustained attempts=%d spawn=%v clear=%v up=%v", s.attempts, spawn, clearCap, gate.Up)
	}
}

func TestTextclsHealthLoopBootGraceDoesNotRestart(t *testing.T) {
	now := time.Date(2026, 10, 16, 20, 28, 18, 0, time.UTC)
	s, gate, spawn, exhausted, clearCap := stepTextclsLoop(newTextclsLoop(), now, false, "connection refused", false, 0, true)
	if spawn || exhausted || clearCap || s.attempts != 0 || s.loggedExhausted || !s.nextRestart.IsZero() {
		t.Fatalf("booting spawn=%v exhausted=%v clear=%v attempts=%d logged=%v next=%s", spawn, exhausted, clearCap, s.attempts, s.loggedExhausted, s.nextRestart)
	}
	status, last, apply := textclsJobStatus(gate)
	if !apply || status != "waiting_model" || !strings.Contains(last, "runtime is down") || !strings.Contains(last, "connection refused") {
		t.Fatalf("status=%s apply=%v last=%q", status, apply, last)
	}
	if !gate.Known || gate.Up || gate.ProbeError != "connection refused" || gate.Restarting {
		t.Fatalf("gate=%+v", gate)
	}
	now = now.Add(textclsHealthInterval)
	s, gate, spawn, exhausted, clearCap = stepTextclsLoop(s, now, false, "connection refused", false, archive.RuntimeFailureCap, true)
	if spawn || exhausted || clearCap || s.attempts != 0 || s.loggedExhausted || !s.nextRestart.IsZero() {
		t.Fatalf("still booting spawn=%v exhausted=%v clear=%v attempts=%d logged=%v next=%s", spawn, exhausted, clearCap, s.attempts, s.loggedExhausted, s.nextRestart)
	}
	if gate.DownFor != textclsHealthInterval || gate.ProbeError != "connection refused" {
		t.Fatalf("gate=%+v", gate)
	}
	status, last, apply = textclsJobStatus(gate)
	if !apply || status != "waiting_model" || !strings.Contains(last, "runtime is down") {
		t.Fatalf("status=%s apply=%v last=%q", status, apply, last)
	}
	// Grace elapsed and the port is still refused: the cap behavior is unchanged.
	now = now.Add(textclsStartupGrace)
	s, _, spawn, exhausted, clearCap = stepTextclsLoop(s, now, false, "connection refused", false, 0, false)
	if !spawn || exhausted || clearCap || s.attempts != 1 {
		t.Fatalf("after grace attempts=%d spawn=%v exhausted=%v clear=%v", s.attempts, spawn, exhausted, clearCap)
	}
}

func TestTextclsRestartInFlightDoesNotSpawnAgain(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	_, gate, spawn, _, _ := stepTextclsLoop(newTextclsLoop(), now, false, "connection refused", true, 0, false)
	if spawn {
		t.Fatal("spawned while a restart was in flight")
	}
	status, last, apply := textclsJobStatus(gate)
	if !apply || status != "waiting_model" || !strings.Contains(last, "runtime is down") {
		t.Fatalf("status=%s apply=%v last=%q", status, apply, last)
	}
}

func TestObservationsCountOnlyTextclsRestart(t *testing.T) {
	down := map[string]probeHit{"textcls": {status: "down", err: "connection refused"}}
	gate := textclsGate{Known: true, Attempts: 1, MaxAttempts: textclsMaxRestarts, Restarting: true, ProbeError: "connection refused"}
	obs, jobs := observationsFrom(down, gate, true, false)
	var textcls, ollama archive.RuntimeObservation
	for _, ob := range obs {
		switch ob.Name {
		case "textcls":
			textcls = ob
		case "ollama":
			ollama = ob
		}
	}
	if !textcls.CountFailure || textcls.ClearCap || textcls.Status != "down" || !strings.Contains(textcls.LastError, "runtime is down") {
		t.Fatalf("textcls %+v", textcls)
	}
	if ollama.CountFailure || ollama.Status != "down" {
		t.Fatalf("ollama %+v", ollama)
	}
	if jobs != (archive.RuntimeJobUpdate{}) {
		t.Fatalf("jobs %+v", jobs)
	}
	obs, _ = observationsFrom(down, gate, false, false)
	for _, ob := range obs {
		if ob.CountFailure {
			t.Fatalf("counted without a restart: %+v", ob)
		}
	}
	up := map[string]probeHit{"textcls": {status: "up"}}
	gate = textclsGate{Known: true, Up: true, MaxAttempts: textclsMaxRestarts}
	obs, jobs = observationsFrom(up, gate, false, true)
	for _, ob := range obs {
		if ob.Name == "textcls" {
			textcls = ob
		}
	}
	if textcls.Status != "up" || textcls.LastError != "" || !textcls.ClearCap || textcls.CountFailure {
		t.Fatalf("recovered textcls %+v", textcls)
	}
	if jobs != (archive.RuntimeJobUpdate{}) {
		t.Fatalf("jobs %+v", jobs)
	}
}

func textclsUnavailableAt(g textclsGate) error {
	setTextclsGate(g)
	t := textclsUnavailable()
	setTextclsGate(textclsGate{})
	return t
}
