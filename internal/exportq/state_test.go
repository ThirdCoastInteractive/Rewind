package exportq

import "testing"

func TestDecorateJobExplainsBlockedAndVerified(t *testing.T) {
	queued := DecorateJob(Job{ID: "h", Status: "queued", Priority: 1, Position: 1, HoldReason: "word time missing"}, QueueGateView{})
	if queued.State != "queued" || queued.BlockedReason != "" || queued.Position != 1 {
		t.Fatalf("%#v", queued)
	}
	full := DecorateJob(Job{ID: "q", Status: "queued", Position: 1}, QueueGateView{Concurrency: 4, Processing: 4})
	if full.State != "queued" || full.WaitReason != "encoder slots are full (4/4)" {
		t.Fatalf("%#v", full)
	}
	paused := DecorateJob(Job{ID: "p", Status: "queued", Position: 2}, QueueGateView{Paused: true, Concurrency: 4, Processing: 0})
	if paused.State != "blocked" || paused.WaitReason != "export queue is paused" {
		t.Fatalf("%#v", paused)
	}
	verified := DecorateJob(Job{ID: "r", Status: "ready", CensorResult: &CensorResult{Status: "ok"}}, QueueGateView{})
	if verified.State != "censor-verified" {
		t.Fatalf("%#v", verified)
	}
	rendered := DecorateJob(Job{ID: "d", Status: "ready"}, QueueGateView{})
	if rendered.State != "rendered" {
		t.Fatalf("%#v", rendered)
	}
	running := DecorateJob(Job{ID: "x", Status: "processing"}, QueueGateView{})
	if running.State != "processing" {
		t.Fatalf("%#v", running)
	}
	frame := DecorateJob(Job{ID: "f", Status: "queued", Kind: "frame", Position: 1}, QueueGateView{Paused: true, Concurrency: 4, Processing: 4})
	if frame.State != "queued" || frame.WaitReason != "" || frame.BlockedReason != "" {
		t.Fatalf("%#v", frame)
	}
}

func TestPendingCensorResultFromOlderAttemptIsHidden(t *testing.T) {
	for _, status := range []string{"queued", "processing"} {
		job := DecorateJob(Job{Status: status, CensorResult: &CensorResult{Status: "disabled"}}, QueueGateView{})
		if job.CensorResult != nil {
			t.Fatalf("%s exposes stale result: %+v", status, job.CensorResult)
		}
	}
}
